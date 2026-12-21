package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
)

// serveUnix answers every request with handler on a fresh socket, as a
// daemon of this CLI's API version from before the RPCs.
func serveUnix(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	// Socket paths have a length limit that t.TempDir can exceed.
	dir, err := os.MkdirTemp("", "sbc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(control.APIVersionHeader, strconv.Itoa(api.Version))
		if !strings.HasPrefix(r.URL.Path, "/v1/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		handler(w, r)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// A daemon that fails the reconnect (a busy database, say) is retried, and
// again, until it answers; an answer refusing the attach ends the retries
// and is what the caller gets. Each wait is on the injected clock: nothing
// is retried until the test moves it.
func TestReconnectKeepsRetryingThroughRepeatedFailuresUntilRefused(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	sock := serveUnix(t, func(w http.ResponseWriter, _ *http.Request) {
		status := http.StatusServiceUnavailable
		if attempts.Add(1) == 3 {
			status = http.StatusNotFound
		}
		// A daemon of the time answered with a bare error body, no code.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(control.ErrorBody{Error: assert.AnError.Error()})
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
	sock := serveUnix(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(control.ErrorBody{Error: "stopping"})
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
// wall clock never shows on clk, so it counts none; the minute is a safety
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
		case <-time.After(time.Minute):
			require.FailNow(t, "nothing waits on the injected clock")
			return n
		}
	}
}

// The daemon's answer to an attach: the attached frame, then more frames,
// as the lines of one stream.
func serveAttachFrames(t *testing.T, frames ...api.AttachFrame) *attachRun {
	t.Helper()
	sock := serveUnix(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		for i := range frames {
			_ = enc.Encode(&frames[i])
		}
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
	case <-time.After(time.Minute): // a safety net, never the synchronisation
		require.FailNow(t, "follow went on to reconnect")
	}
}
