package control

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// Follow's first open is the caller's to hear about: an error from it ends
// the follow, unless the follow was cancelled, which is a quiet end.
func TestFollowEndsOnAFailedFirstOpen(t *testing.T) {
	t.Parallel()
	failed := errors.New("no such thing")
	opts := func() *FollowOptions[echo] {
		return &FollowOptions[echo]{
			Open: func(context.Context) (*StreamReader[echo], error) { return nil, failed },
			Each: func(*echo, []byte) error { return nil },
		}
	}
	assert.ErrorIs(t, Follow(context.Background(), opts()), failed)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	assert.NoError(t, Follow(cancelled, opts()), "a follow that was cancelled ends without an error")
}

// What the caller's Each refuses ends the follow with that error, not as a
// lost stream to open again.
func TestFollowEndsWhenEachFails(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	c := ts.client("")
	stop := errors.New("enough")
	opens := 0
	err := Follow(context.Background(), &FollowOptions[echo]{
		Open: func(ctx context.Context) (*StreamReader[echo], error) {
			opens++
			return OpenStream(ctx, c, countRoute, nil)
		},
		Each: func(*echo, []byte) error { return stop },
	})
	assert.ErrorIs(t, err, stop)
	assert.Equal(t, 1, opens)
}

// A server made with no error codes still answers: what it has no code for
// is a generic 500.
func TestAServerWithNoErrorCodesStillAnswers(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: quiet, Version: "v1"})
	Handle(s, failRoute, func(*Request, *api.None) (*api.OK, error) { return nil, errors.New("boom") })
	s.Start(l, tokens{})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	_, err = Call(context.Background(), NewClient(sock, "", WithVersion("v1")), failRoute, nil, Params("x"))
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Status)
}

// cuttingDaemon is a daemon that stops partway through every answer, having
// sent body of it: what a call meets as the daemon restarts.
func cuttingDaemon(t *testing.T, body string) *Client {
	t.Helper()
	sock := filepath.Join(shortDir(t), "s.sock")
	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(RPCHeader, "1")
		w.Header().Set(APIVersionHeader, strconv.Itoa(api.Version))
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return NewClient(sock, "")
}

// An answer cut off partway is the daemon going, as a connection refused
// is: a follow's own call meeting it resumes the follow rather than ending
// it on "unexpected EOF".
func TestAnAnswerCutOffIsTheDaemonGoing(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{"before its body": "", "partway through its body": "{"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Call(context.Background(), cuttingDaemon(t, body), echoRoute, &echo{})
			var cut *CutOffError
			require.ErrorAs(t, err, &cut)
			assert.True(t, Unreachable(err), "%v", err)
			assert.False(t, Refused(err), "%v", err)
			assert.ErrorIs(t, AsLost(err), ErrStreamLost)
		})
	}
}

func TestAFollowWhoseOwnCallIsCutOffIsResumed(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	c, cutting := ts.client(""), cuttingDaemon(t, "{")
	lost := 0
	var opens []bool
	var got []string
	err := Follow(context.Background(), &FollowOptions[echo]{
		Open: func(ctx context.Context) (*StreamReader[echo], error) { return OpenStream(ctx, c, countRoute, nil) },
		Each: func(v *echo, _ []byte) error { got = append(got, v.Text); return nil },
		Lost: func(error) { lost++ },
		Opened: func(ctx context.Context, resumed bool) error {
			opens = append(opens, resumed)
			if !resumed {
				_, err := Call(ctx, cutting, echoRoute, &echo{})
				return AsLost(err)
			}
			return nil
		},
		RetryEvery: time.Millisecond, RetryMax: time.Millisecond,
	})
	require.NoError(t, err)
	assert.Equal(t, []bool{false, true}, opens)
	assert.Equal(t, 1, lost)
	assert.Equal(t, []string{"one", "two"}, got)
}

// instantClock is a clock whose waits are over as soon as they begin, and
// says how long each was.
type instantClock struct {
	clock.Real
	mu    sync.Mutex
	waits []time.Duration
}

func (c *instantClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.waits = append(c.waits, d)
	c.mu.Unlock()
	done := make(chan time.Time, 1)
	done <- time.Time{}
	return done
}

// A daemon that is still down (or busy) is tried again, after waits that
// double until RetryMax holds them; only a refusal ends the follow.
func TestFollowRetriesAFailingDaemonWithGrowingWaits(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	c := ts.client("")
	clk := &instantClock{}
	opens := 0
	var got []string
	err := Follow(testwait.Context(t, "the follow to end"), &FollowOptions[echo]{
		Open: func(ctx context.Context) (*StreamReader[echo], error) {
			opens++
			switch {
			case opens == 1:
				return OpenStream(ctx, c, cutRoute, nil)
			case opens < 6:
				return nil, &APIError{Status: http.StatusServiceUnavailable, Message: "database is locked"}
			}
			return OpenStream(ctx, c, countRoute, nil)
		},
		Each:       func(v *echo, _ []byte) error { got = append(got, v.Text); return nil },
		RetryEvery: 10 * time.Millisecond, RetryMax: 35 * time.Millisecond, Clock: clk,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "one", "two"}, got)
	ms := time.Millisecond
	assert.Equal(t, []time.Duration{10 * ms, 20 * ms, 35 * ms, 35 * ms, 35 * ms}, clk.waits)
}

// A follow that is cancelled while its stream is read ends quietly: the
// stream it cut isn't lost, so nothing is told of it.
func TestFollowCancelledMidStreamIsNotALoss(t *testing.T) {
	t.Parallel()
	ts := serve(t, tokens{})
	c := ts.client("")
	ctx, cancel := context.WithCancel(testwait.Context(t, "the follow to end"))
	defer cancel()
	lost := 0
	err := Follow(ctx, &FollowOptions[echo]{
		Open: func(ctx context.Context) (*StreamReader[echo], error) { return OpenStream(ctx, c, foreverRt, nil) },
		Each: func(*echo, []byte) error { cancel(); return nil },
		Lost: func(error) { lost++ },
	})
	assert.NoError(t, err)
	assert.Zero(t, lost)
}
