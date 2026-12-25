package control

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
)

// The kit logs every call, which would drown the daemon's log, and each
// refusal a second time. What only it knows of stays.
func TestTheKitsLogIsWhatTheDaemonsLacks(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	sock := filepath.Join(shortDir(t), "run", "s.sock")
	l, err := Listen(sock, quiet)
	require.NoError(t, err)
	s := NewServer(&ServerOptions{Logger: slog.New(slog.NewTextHandler(logs, nil)), Version: "v1"})
	Handle(s, echoRoute, func(_ *Request, in *echo) (*echo, error) { return in, nil })
	Handle(s, mineRoute, func(*Request, *api.None) (*api.OK, error) { panic("secret") })
	s.Start(l, tokens{})
	t.Cleanup(func() { _ = s.Stop(t.Context()) })
	c := NewClient(sock, "", WithVersion("v1"))

	_, err = Call(t.Context(), c, echoRoute, &echo{Text: "hi"})
	require.NoError(t, err)
	assert.Empty(t, logs.String())

	_, err = Call(t.Context(), c, newerEchoRoute, &newerEcho{Extra: "x"})
	require.ErrorIs(t, err, ErrBadRequest)
	assert.Equal(t, 1, strings.Count(logs.String(), "\n"), logs.String())

	_, err = Call(t.Context(), c, mineRoute, nil)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Status)
	assert.Contains(t, apiErr.Message, "internal error (request ")
	assert.Contains(t, logs.String(), "call panicked")
	assert.NotContains(t, logs.String(), "secret")
}

func TestTheKitsLogIsStillFilteredWithAttributes(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	log := slog.New(&kitLog{slog.NewTextHandler(logs, nil)}).With("service", "x").WithGroup("call")
	log.Info("served")
	log.Error("refused", "err", &answered{rpcError(&pb.ErrorDetail{RequestId: "r1"}, &ErrorCode{Code: "conflict"}, "no")})
	log.Error("refused", "id", "r1", "err", &answered{rpcError(&pb.ErrorDetail{RequestId: "r1"}, &ErrorCode{Code: "conflict"}, "no")})
	assert.Empty(t, logs.String(), "an answered call is left out wherever its error is among the attributes")
	log.Error("panicked", "id", "r2")
	assert.Contains(t, logs.String(), "service=x call.id=r2")
}

// A route served or called as what it isn't would only fail in use.
func TestAStreamIsntACall(t *testing.T) {
	t.Parallel()
	s := NewServer(&ServerOptions{Logger: quiet})
	c := NewClient("unused.sock", "")
	assert.PanicsWithValue(t, "control: "+countRoute.RPC.Procedure()+" is a stream: HandleStream serves it",
		func() { Handle(s, countRoute, nil) })
	assert.PanicsWithValue(t, "control: "+echoRoute.RPC.Procedure()+" isn't a stream: Handle serves it",
		func() { HandleStream(s, echoRoute, nil) })
	assert.PanicsWithValue(t, "control: "+countRoute.RPC.Procedure()+" is a stream: OpenStream calls it",
		func() { _, _ = Call(t.Context(), c, countRoute, nil) })
	assert.PanicsWithValue(t, "control: "+echoRoute.RPC.Procedure()+" isn't a stream: Call calls it",
		func() { _, _ = OpenStream(t.Context(), c, echoRoute, &echo{}) })
}

// The client gives up on a call first, and a transfer or a stream isn't held
// to the pace of a small call.
func TestACallsLimitsAreItsRoutes(t *testing.T) {
	t.Parallel()
	l := limitsOf(echoRoute)
	assert.Greater(t, l.Handle, DefaultTimeout)
	assert.Zero(t, l.MaxMessage, "the server's")
	l = limitsOf(api.HandBackRoute)
	assert.Greater(t, l.Handle, api.HandBackRoute.Timeout)
	l = limitsOf(api.ArtifactGetRoute)
	assert.Equal(t, api.TransferTimeout, l.Write)
	l = limitsOf(api.ArtifactAddRoute)
	assert.Equal(t, api.TransferTimeout, l.Read)
	l = limitsOf(countRoute)
	assert.Equal(t, pausedReader, l.Write)
	large := echoRoute
	large.MaxBody = 12 << 20
	assert.Equal(t, 12<<20, limitsOf(large).MaxMessage)
}

type deadlineWriter struct {
	http.ResponseWriter
	set []time.Time
}

func (w *deadlineWriter) SetWriteDeadline(at time.Time) error {
	w.set = append(w.set, at)
	return nil
}

func TestARequestStartsWithoutTheLastOnesDeadline(t *testing.T) {
	t.Parallel()
	w := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	unhurried(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		assert.Equal(t, []time.Time{{}}, w.set)
	})).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Len(t, w.set, 1)
}
