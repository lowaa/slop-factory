package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths/pathstest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/state/statetest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// testPaths is a daemon's paths, its databases there already.
func testPaths(t *testing.T) *paths.Paths {
	t.Helper()
	p := freshPaths(t)
	statetest.Seed(t, p)
	return p
}

// freshPaths is the paths of a daemon that has never run.
func freshPaths(t *testing.T) *paths.Paths {
	t.Helper()
	home := t.TempDir()
	// The runtime dir is kept short: socket paths have a length limit.
	rt, err := os.MkdirTemp("", "sbd")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(rt) })
	return pathstest.Linux(t, home, rt)
}

func newDaemon(t *testing.T, p *paths.Paths) *Daemon {
	t.Helper()
	return newDaemonWithConfig(t, p, nil)
}

func newDaemonWithConfig(t *testing.T, p *paths.Paths, raw []byte) *Daemon {
	t.Helper()
	cfg, err := config.Parse(raw, p.Config.Path, t.TempDir())
	require.NoError(t, err)
	fixed := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	d, err := New(&Options{
		Config: cfg, Paths: p, Logger: slog.New(slog.DiscardHandler), Clock: clock.Func(func() time.Time { return fixed }),
		TmuxSocket: testSocket(t),
	})
	require.NoError(t, err)
	return d
}

// A briefing that isn't there is found when the daemon starts, not when
// its first agent does.
func TestNewRefusesAMissingBriefing(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	cfg, err := config.Parse([]byte("briefing_path: nowhere.md\n"), p.Config.Path, t.TempDir())
	require.NoError(t, err)
	_, err = New(&Options{Config: cfg, Paths: p, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}})
	assert.ErrorContains(t, err, "briefing_path")
}

// userClient and agentClient talk to the daemon at p as the CLI does.
func userClient(p *paths.Paths) *control.Client { return agentClient(p, "") }

func agentClient(p *paths.Paths, token string) *control.Client {
	return control.NewClient(p.Socket(), token, control.WithErrors(ErrorCodes()))
}

// run starts d and returns a stop function that waits for Run to return.
func run(t *testing.T, d *Daemon, p *paths.Paths) func() error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	select {
	case <-d.Ready():
	case err := <-done:
		require.NoError(t, err, "the daemon exited before it was ready")
	}
	// The lead sweep it starts with runs beside the test: let it find nothing,
	// not what the test is about to make.
	if d.leadSweeper != nil {
		<-d.leadSweeper.FirstRun()
	}
	var once sync.Once
	var runErr error
	stop := func() error {
		once.Do(func() { cancel(); runErr = <-done })
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	return stop
}

func TestHealthAnswersOverTheSocket(t *testing.T) {
	t.Parallel()
	p := freshPaths(t)
	run(t, newDaemon(t, p), p)

	h, err := control.Call(context.Background(), userClient(p), api.HealthRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, os.Getpid(), h.PID)
	assert.Equal(t, p.Socket(), h.Socket)
	assert.Equal(t, time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC), h.StartedAt)
	assert.Equal(t, version.Revision(), h.Revision, "health reports this daemon's build revision")
	assert.Nil(t, h.TicketFeed, "the feed reads its log")
}

// A feed that can't read its system is in health's answer, with why and
// since when, so the CLI can say no ticket change is getting through.
func TestHealthSaysWhenTheFeedIsFailing(t *testing.T) {
	t.Parallel()
	assert.Nil(t, feedProblem(tickets.FeedHealth{}))
	since := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	assert.Equal(t, &api.FeedProblem{Error: "connection refused", Since: since},
		feedProblem(tickets.FeedHealth{Err: errors.New("connection refused"), Since: since}))
}

func TestASecondDaemonIsRefused(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)

	second := newDaemon(t, p)
	second.opts.LockWait = -1
	assert.ErrorIs(t, second.Run(context.Background()), ErrAlreadyRunning)
}

func TestStoppingRemovesTheSocketAndReleasesTheLock(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	stop := run(t, newDaemon(t, p), p)
	require.NoError(t, stop())

	_, err := os.Stat(p.Socket())
	assert.ErrorIs(t, err, os.ErrNotExist)
	// A new daemon can start: the lock was released.
	run(t, newDaemon(t, p), p)
}

// A ticketing system that won't open stops the daemon at start, with what
// it had opened closed.
func TestADaemonWhoseTicketingWontOpenReleasesItsLocks(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	cfg, err := config.Parse(nil, p.Config.Path, t.TempDir())
	require.NoError(t, err)
	cfg.Ticketing.System = "jira"
	d, err := New(&Options{Config: cfg, Paths: p, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, TmuxSocket: testSocket(t)})
	require.NoError(t, err)
	require.ErrorIs(t, d.Run(context.Background()), backends.ErrUnavailable)
	// Its locks went with it: a daemon starts on the same paths.
	run(t, newDaemon(t, p), p)
}

func TestAgentTokensAreRefusedUntilAgentsExist(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	run(t, newDaemon(t, p), p)
	_, err := control.Call(context.Background(), agentClient(p, "some-token"), api.HealthRoute, nil)
	var apiErr *control.APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
	assert.ErrorIs(t, err, control.ErrUnknownToken)
}

func TestNewValidatesOptions(t *testing.T) {
	t.Parallel()
	_, err := New(&Options{})
	assert.Error(t, err)
}

// An agent's token reaches the ticket rules as that agent: the rules that
// tell the user apart from agents (only the user sets AutoMerge) hold over
// the socket.
func TestAnAgentTokenActsAsThatAgentOnTickets(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)

	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t"})
	require.NoError(t, err)
	token, err := control.NewToken()
	require.NoError(t, err)
	_, err = d.state.Agents.Create(ctx, &state.NewAgent{
		ID: "a1", Ticket: ident.TicketID(tk.ID), Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(token),
	})
	require.NoError(t, err)
	agent := agentClient(p, token)

	on := true
	_, err = control.Call(ctx, agent, api.UpdateTicketRoute, &api.TicketChange{AutoMerge: &on}, control.Params(tk.ID))
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.Status)
	assert.Contains(t, apiErr.Message, "only the user may set AutoMerge")
	assert.ErrorIs(t, err, tickets.ErrNotPermitted, "the ticket rules' sentinel, across the socket")

	c, err := control.Call(ctx, agent, api.CommentRoute, &api.NewComment{Body: "decided"}, control.Params(tk.ID))
	require.NoError(t, err)
	assert.Equal(t, api.Principal{Kind: "agent", Agent: "a1", Ticket: tk.ID}, c.Author)
}

// testSocket names a tmux server of the test's own: a daemon that hosts its
// harnesses in tmux must never reach the user's.
func testSocket(t *testing.T) string {
	t.Helper()
	b := make([]byte, 6)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return "sbt-" + hex.EncodeToString(b)
}
