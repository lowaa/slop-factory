package control_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/control"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
	"github.com/lowaa/slop-factory/slop-voice/internal/service"
)

type reloader func(context.Context) ([]*service.Applied, error)

func (r reloader) Reload(ctx context.Context) ([]*service.Applied, error) { return r(ctx) }

// socket is a path short enough for one, which t.TempDir's may not be.
func socket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sv")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "run", "s")
}

func listen(t *testing.T, path string, r reloader) *control.Server {
	t.Helper()
	s, err := control.Listen(t.Context(), &control.Options{Socket: path, Config: "/etc/c.yaml", Reloader: r, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestReload(t *testing.T) {
	t.Parallel()
	path := socket(t)
	var fail error
	asked := 0
	listen(t, path, func(context.Context) ([]*service.Applied, error) {
		asked++
		return []*service.Applied{{Kind: config.Synthesis, Change: service.Loaded}}, fail
	})
	for _, name := range []string{"", "/etc/c.yaml"} {
		a, err := control.Reload(t.Context(), path, name)
		require.NoError(t, err)
		assert.Empty(t, a.Error)
		assert.Equal(t, "/etc/c.yaml", a.Config)
		assert.Equal(t, service.Loaded, a.Applied[0].Change)
	}
	a, err := control.Reload(t.Context(), path, "/etc/other.yaml")
	require.NoError(t, err)
	assert.Contains(t, a.Error, "uses /etc/c.yaml, not /etc/other.yaml")
	assert.Equal(t, 2, asked, "it wasn't asked to")

	fail = &service.ReloadError{Problems: []*service.Problem{{Kind: config.Synthesis, Profile: "p", Model: "m", Reason: provider.ReasonModelDamaged}}}
	a, err = control.Reload(t.Context(), path, "")
	require.NoError(t, err)
	assert.Equal(t, "synthesis provider p: model_damaged", a.Error)
	assert.Equal(t, "m", a.Problems[0].Model)
	assert.Empty(t, a.Applied)
	fail = errors.New("config: bad")
	a, err = control.Reload(t.Context(), path, "")
	require.NoError(t, err)
	assert.Equal(t, "config: bad", a.Error)
}

func TestAddress(t *testing.T) {
	t.Parallel()
	path := socket(t)
	_, err := control.Address(t.Context(), path)
	require.ErrorIs(t, err, control.ErrNotRunning)
	s, err := control.Listen(t.Context(), &control.Options{Socket: path, Address: "192.0.2.1:7440", Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	at, err := control.Address(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.1:7440", at)
}

func TestOnlyTheOwnerCanReachIt(t *testing.T) {
	t.Parallel()
	path := socket(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.Chmod(filepath.Dir(path), 0o755)) // someone loosened it
	listen(t, path, nil)
	info, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestWhatIsAlreadyThere(t *testing.T) {
	t.Parallel()
	path := socket(t)
	_, err := control.Reload(t.Context(), path, "")
	require.ErrorIs(t, err, control.ErrNotRunning)
	s := listen(t, path, nil)
	o := &control.Options{Socket: path, Logger: slog.New(slog.DiscardHandler)}
	_, err = control.Listen(t.Context(), o)
	require.ErrorContains(t, err, "already running")
	require.NoError(t, s.Close())

	// What a killed service leaves.
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, l.Close())
	_, err = control.Reload(t.Context(), path, "")
	require.ErrorIs(t, err, control.ErrNotRunning)
	listen(t, path, nil)

	for _, bad := range []string{"/dev/null/x/s", filepath.Join(filepath.Dir(path), strings.Repeat("x", 200))} {
		o.Socket = bad
		_, err = control.Listen(t.Context(), o)
		require.Error(t, err)
	}
}

func TestAReloadEndsWithItsCallerAndWithTheService(t *testing.T) {
	t.Parallel()
	path := socket(t)
	began, ended := make(chan struct{}), make(chan error, 2)
	s := listen(t, path, func(ctx context.Context) ([]*service.Applied, error) {
		began <- struct{}{}
		<-ctx.Done()
		ended <- ctx.Err()
		return nil, ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-began; cancel() }()
	_, err := control.Reload(ctx, path, "")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, <-ended, context.Canceled)

	closed := make(chan error, 1)
	go func() { <-began; closed <- s.Close() }()
	a, err := control.Reload(t.Context(), path, "")
	if err == nil { // the answer may get out before the connection is cut
		assert.Contains(t, a.Error, "canceled")
	}
	require.NotErrorIs(t, err, control.ErrNotRunning)
	require.NoError(t, <-closed)
}

func TestNonsenseIsRefused(t *testing.T) {
	t.Parallel()
	path := socket(t)
	listen(t, path, nil)
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	res, err := c.Post("http://x/reload", "application/json", strings.NewReader("?"))
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	assert.Equal(t, http.StatusBadRequest, res.StatusCode)

	other := socket(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o700))
	l, err := net.Listen("unix", other)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()
	_, err = control.Reload(t.Context(), other, "")
	require.ErrorContains(t, err, "answered 404")
}
