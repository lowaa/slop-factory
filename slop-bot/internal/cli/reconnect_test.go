package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// Refusals a daemon answers with, by their status alone: the CLI's client
// here knows neither code.
var (
	errBusy   = errors.New("database is locked")
	errGone   = errors.New("no such attach")
	attachErr = control.NewErrors(control.ErrorCode{Err: errBusy, Code: "busy", Status: http.StatusServiceUnavailable},
		control.ErrorCode{Err: errGone, Code: "gone", Status: http.StatusNotFound})
)

// serveUnix serves what register gives it on a fresh socket.
func serveUnix(t *testing.T, register func(*control.Server)) string {
	t.Helper()
	// Socket paths have a length limit that t.TempDir can exceed.
	dir, err := os.MkdirTemp("", "sbc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	serveOn(t, sock, &control.ServerOptions{Errors: attachErr}, register)
	return sock
}

// A daemon that fails the reconnect (a busy database, say) is retried, and
// again, until it answers; an answer refusing the attach ends the retries
// and is what the caller gets. Each wait is on the injected clock: nothing
// is retried until the test moves it.
func TestReconnectKeepsRetryingThroughRepeatedFailuresUntilRefused(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	sock := serveUnix(t, func(s *control.Server) {
		control.HandleStream(s, api.AttachRoute, func(*control.Request, *api.AttachRequest, *control.Stream[api.AttachFrame]) error {
			if attempts.Add(1) == 3 {
				return errGone
			}
			return errBusy
		})
	})
	clk := clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	at := &attachRun{client: control.NewClient(sock, ""), agent: "a1", holder: "h", clock: clk}

	var body *attachStream
	var err error
	done := make(chan struct{})
	go func() { defer close(done); body, err = at.reconnect(context.Background()) }()
	assert.Equal(t, 3, driveClock(t, clk, done), "it waited on the clock before each attempt")

	assert.Nil(t, body)
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Status)
	assert.EqualValues(t, 3, attempts.Load(), "two failures were retried, the refusal was not")
}

// The hand-back retries a daemon that doesn't answer on the injected clock,
// and gives up once handBackFor has passed on it, leaving the lease to
// hand the agent back.
func TestHandBackRetriesOnTheClockThenGivesUp(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	sock := serveUnix(t, func(s *control.Server) {
		control.Handle(s, api.HandBackRoute, func(*control.Request, *api.HandBack) (*api.HandedBack, error) {
			attempts.Add(1)
			return nil, errBusy
		})
	})
	clk := clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	var said strings.Builder
	at := &attachRun{client: control.NewClient(sock, ""), agent: "a1", holder: "h", clock: clk, stderr: &said}

	done := make(chan struct{})
	go func() { defer close(done); at.handBack(context.Background()) }()
	assert.Greater(t, driveClock(t, clk, done), 2, "it waited on the clock between attempts")

	assert.Greater(t, attempts.Load(), int32(2), "it retried")
	assert.Contains(t, said.String(), "Its lease expiring will hand it back")
}

// driveClock moves clk past each wait the code under test makes on it,
// until done closes, and returns how many it moved past. A wait on the
// wall clock never shows on clk, so it counts none; testwait.Limit is a safety
// net, never the synchronisation.
func driveClock(t *testing.T, clk *clock.Fake, done <-chan struct{}) int {
	t.Helper()
	for n := 0; ; n++ {
		waited := make(chan struct{})
		go func() { clk.BlockUntil(1); close(waited) }()
		select {
		case <-done:
			return n
		case <-waited:
			clk.Advance(retryMax)
		case <-time.After(testwait.Limit):
			require.FailNow(t, "nothing waits on the injected clock")
			return n
		}
	}
}

// serveAttachFrames answers an attach with frames, and then the connection is
// cut, as a daemon dying would.
func serveAttachFrames(t *testing.T, frames ...api.AttachFrame) *attachRun {
	t.Helper()
	sock := serveUnix(t, func(s *control.Server) {
		control.HandleStream(s, api.AttachRoute, func(_ *control.Request, _ *api.AttachRequest, out *control.Stream[api.AttachFrame]) error {
			for i := range frames {
				_ = out.Send(&frames[i])
			}
			panic(http.ErrAbortHandler)
		})
	})
	return &attachRun{client: control.NewClient(sock, ""), agent: "a1", holder: "h", stderr: io.Discard}
}

// supervise goes on waiting for the TUI when the frames stop (the follow
// gave up), and still has the agent handed back once the TUI exits.
func TestSuperviseOutlivesAClosedFrameStream(t *testing.T) {
	t.Parallel()
	at := &attachRun{stderr: io.Discard}
	tui := &tuiProcess{exited: make(chan struct{})}
	frames := make(chan api.AttachFrame)
	close(frames)
	sigs := make(chan os.Signal)
	result := make(chan bool, 1)
	go func() { result <- at.supervise(tui, sigs, frames) }()

	// With the TUI still running, supervise must go on taking signals after
	// seeing the stream closed.
	// Each pass of supervise's loop picks at random between a ready signal
	// and the closed stream, so a supervise that ended on the closed stream
	// takes this many signals first only once in 2^32.
	for range 32 {
		select {
		case sigs <- syscall.SIGWINCH:
		case <-result:
			require.FailNow(t, "supervise returned while the TUI was still running")
		}
	}
	close(tui.exited)
	assert.True(t, <-result, "the agent still needs handing back")
}

// The stream ending is the attach ending, not a daemon to reconnect to, once
// the daemon has said the attach is over; follow then closes its frames, so
// the supervisor stops expecting any.
func TestFollowEndsWithTheStreamOnceTheAttachIsOver(t *testing.T) {
	t.Parallel()
	at := serveAttachFrames(t, api.AttachFrame{Type: api.FrameAttached, Attach: &api.Attachment{Agent: "a1"}})
	// Never advanced: a reconnect would wait on it for good.
	at.clock = clock.NewFake(time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	at.ending.Store(true)
	body, _, err := at.open(context.Background(), "a1", &api.AttachRequest{})
	require.NoError(t, err)

	out := make(chan api.AttachFrame)
	go at.follow(context.Background(), body, out)
	select {
	case _, open := <-out:
		assert.False(t, open, "no frame came, only the close")
	case <-time.After(testwait.Limit): // a safety net, never the synchronisation
		require.FailNow(t, "follow went on to reconnect")
	}
}
