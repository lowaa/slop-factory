package terminal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

func TestBlockingMasterSupportsDeadlines(t *testing.T) {
	t.Parallel()
	master, slave, err := pty.Open()
	require.NoError(t, err)
	defer func() { _ = master.Close(); _ = slave.Close() }()

	// Match a PTY opened as a blocking raw descriptor, as on macOS.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	blocking := os.NewFile(uintptr(fd), master.Name())
	defer func() { _ = blocking.Close() }()
	pollable, err := pollableMaster(blocking)
	require.NoError(t, err)
	defer func() { _ = pollable.Close() }()
	require.NoError(t, pollable.SetWriteDeadline(time.Now().Add(ioTimeout)))
	require.NoError(t, pollable.SetReadDeadline(time.Unix(1, 0)))
	_, err = pollable.Read(make([]byte, 1))
	assert.ErrorIs(t, err, os.ErrDeadlineExceeded)
}

func TestHeartbeatRetriesTransientErrorsUntilLeaseLoss(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = c.CloseNow() }()
		<-c.CloseRead(r.Context()).Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(testwait.Context(t, "the heartbeats"))
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	c.CloseRead(ctx)
	clk := clock.NewFake(time.Now())
	s := &session{ctx: ctx, cancel: cancel, conn: c, owner: &Terminals{Clock: clk, Lease: 30 * time.Second}}
	s.ready.Store(true)
	results := make(chan error)
	go s.keepAlive(func(ctx context.Context) error {
		select {
		case err := <-results:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	clk.BlockUntil(1)
	for _, result := range []error{errors.New("database busy"), nil, agents.ErrNotAttached} {
		clk.Advance(10 * time.Second)
		select {
		case results <- result:
		case <-ctx.Done():
			t.Fatalf("heartbeat stopped before the next renewal: %v", ctx.Err())
		}
	}
	<-ctx.Done()
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestResize(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{`{}`, `{"cols":10,"rows":0}`, `{"cols":501,"rows":1}`, `{"cols":1,"rows":501}`, `{"command":"launch"}`} {
		_, ok := parseFrame(websocket.MessageText, []byte(bad))
		assert.False(t, ok)
	}
	f, ok := parseFrame(websocket.MessageText, []byte(`{"cols":92,"rows":31}`))
	require.True(t, ok)
	p, err := start(&harness.LaunchSpec{Path: "cat"})
	require.NoError(t, err)
	defer p.close()
	require.NoError(t, p.resize(f))
	rows, cols, err := pty.Getsize(p.master)
	require.NoError(t, err)
	assert.Equal(t, 31, rows)
	assert.Equal(t, 92, cols)
}

// Whichever end of a terminal goes first ends it. A process's exit, its
// output's end and the attachment's come together, so each is given alone.
func TestATerminalEndsWithWhicheverSideGoesFirst(t *testing.T) {
	t.Parallel()
	gone := make(chan struct{})
	close(gone)
	exited := func(script string) *process {
		cmd := exec.Command("sh", "-c", script)
		_ = cmd.Run()
		return &process{cmd: cmd, exited: gone}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, tc := range map[string]struct {
		ctx   context.Context
		p     *process
		att   agents.Attachment
		ended chan struct{}
		want  bool
	}{
		"the browser detached":     {ctx: cancelled, p: &process{}, want: true},
		"the attachment ended":     {p: &process{}, att: agents.Attachment{Exited: gone}, want: true},
		"the output ended":         {p: &process{}, ended: gone, want: true},
		"the process exited":       {p: exited("exit 0"), want: true},
		"the process exited badly": {p: exited("exit 3"), want: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := tc.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			s := &session{ctx: ctx, input: make(chan frame)}
			assert.Equal(t, tc.want, s.relay(tc.p, &tc.att, tc.ended))
		})
	}
}

func TestUpgradeLimits(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Now())
	ts := &Terminals{Clock: clk}
	for range 128 {
		require.NotEmpty(t, ts.prepare(&upgrade{}))
	}
	assert.Empty(t, ts.prepare(&upgrade{}))
	clk.Advance(time.Minute)
	protocol := ts.prepare(&upgrade{id: "a"})
	require.NotEmpty(t, protocol)
	req := httptest.NewRequest(http.MethodGet, "/terminal/a", nil)
	req.SetPathValue("agent", "a")
	req.Header.Set("Sec-WebSocket-Protocol", protocol)
	rec := httptest.NewRecorder()
	ts.ServeHTTP(rec, req)
	assert.GreaterOrEqual(t, rec.Code, 400, "no WebSocket headers")
	assert.Empty(t, ts.active)
	_, _, ok := ts.Detach(t.Context(), "missing")
	assert.False(t, ok)
	s := ts.take(req, ts.prepare(&upgrade{id: "a"}))
	require.NotNil(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err, ok := ts.Detach(ctx, s.holder)
	require.True(t, ok)
	assert.ErrorIs(t, err, context.Canceled)
	s.finish()
	ts.Stop()
}
