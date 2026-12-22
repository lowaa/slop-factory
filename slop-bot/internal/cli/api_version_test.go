package cli

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

// socketOf is the socket h's CLI calls, its directory made.
func socketOf(t *testing.T, h *harness) string {
	t.Helper()
	sock := filepath.Join(h.runtime, "slop-bot", "slop-bot.sock")
	require.NoError(t, os.MkdirAll(filepath.Dir(sock), 0o700))
	return sock
}

// fakeDaemon serves on h's socket what register gives it, as o says.
func fakeDaemon(t *testing.T, h *harness, o *control.ServerOptions, register func(*control.Server)) {
	t.Helper()
	serveOn(t, socketOf(t, h), o, register)
}

// serveOn serves on sock what register gives it, as o says.
func serveOn(t *testing.T, sock string, o *control.ServerOptions, register func(*control.Server)) {
	t.Helper()
	l, err := control.Listen(sock, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	o.Logger = slog.New(slog.DiscardHandler)
	s := control.NewServer(o)
	register(s)
	s.Start(l, noTokens{})
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
}

// newerAPI is a daemon a version ahead of this CLI, counting the inbox
// reads that got past the version check.
func newerAPI(t *testing.T, h *harness) *atomic.Int32 {
	t.Helper()
	var reads atomic.Int32
	fakeDaemon(t, h, &control.ServerOptions{Version: "newer", APIVersion: api.Version + 1}, func(s *control.Server) {
		control.Handle(s, api.InboxRoute, func(*control.Request, *api.None) (*[]api.Message, error) {
			reads.Add(1)
			return &[]api.Message{}, nil
		})
		control.Handle(s, api.HealthRoute, func(*control.Request, *api.None) (*api.Health, error) {
			return &api.Health{Version: "newer", APIVersion: api.Version + 1}, nil
		})
	})
	return &reads
}

func TestACallToADaemonOnAnotherAPIVersionIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	reads := newerAPI(t, h)

	assert.Equal(t, exitProtocol, h.run(t, "inbox"))
	assert.Contains(t, h.err.String(), fmt.Sprintf("the daemon runs API v%d and this CLI API v%d", api.Version+1, api.Version))
	assert.Contains(t, h.err.String(), "restart it: `slop-bot service restart`")
	assert.Zero(t, reads.Load(), "the daemon acted on a call from another version")
}

// A daemon from before API versions doesn't check them, so the CLI does,
// and won't read its answer.
func TestACallToADaemonFromBeforeAPIVersionsIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	l, err := net.Listen("unix", socketOf(t, h))
	require.NoError(t, err)
	srv := &http.Server{ReadHeaderTimeout: testwait.Limit, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		control.WriteJSON(w, http.StatusOK, []api.Message{})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	assert.Equal(t, exitProtocol, h.run(t, "inbox"))
	assert.Contains(t, h.err.String(), "the daemon runs no API version (it predates them)")
}

// health answers whatever the version, and warns that every other call
// won't.
func TestHealthWarnsOfAnotherAPIVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	newerAPI(t, h)

	require.Equal(t, 0, h.run(t, "health"), h.err.String())
	assert.Contains(t, h.out.String(), "daemon newer running")
	assert.Contains(t, h.err.String(), fmt.Sprintf("warning: the slop-bot CLI and daemon are different versions: the daemon runs API v%d", api.Version+1))
	assert.Contains(t, h.err.String(), "slop-bot service restart")
}

// upgrade-build's CLI is the old binary, and the daemon it waits for the
// new one: a new API version mustn't stop it seeing the daemon come back.
func TestUpgradeWaitsForANewBuildOnANewAPIVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	newerAPI(t, h)

	// No retries: health answers at once, or it never will.
	h.deps.healthWait = time.Nanosecond
	r := &upgradeRun{a: &app{deps: h.deps}}
	got, err := r.awaitDaemon(context.Background(), "newer")
	require.NoError(t, err)
	assert.Equal(t, api.Version+1, got.APIVersion)
}
