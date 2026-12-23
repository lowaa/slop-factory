package webapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"testing"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExpiredDrainClosesActiveConnection(t *testing.T) {
	t.Parallel()
	s, err := Listen(t.Context(), &config.Web{Enabled: true, Listen: "127.0.0.1:0"}, &feed{}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	started := make(chan struct{})
	ended := make(chan struct{})
	s.http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(ended)
	})
	require.NoError(t, s.Start(t.Context()))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+s.Addr(), nil)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		client := &http.Client{Transport: &http.Transport{}}
		defer client.CloseIdleConnections()
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request did not reach handler: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, s.Stop(ctx), context.Canceled)
	assert.Error(t, <-done)
	<-ended
}

func TestAListenAddressThatIsntOneIsRefused(t *testing.T) {
	t.Parallel()
	_, err := Listen(t.Context(), &config.Web{Enabled: true, Listen: "nowhere"}, &feed{}, slog.New(slog.DiscardHandler))
	assert.Error(t, err)
}

// The rest of the daemon runs on without its web server, so the log has to
// say that it went.
func TestAServerThatStopsByItselfIsLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	s, err := Listen(t.Context(), &config.Web{Enabled: true, Listen: "127.0.0.1:0"}, &feed{}, slog.New(slog.NewTextHandler(&logs, nil)))
	require.NoError(t, err)
	require.NoError(t, s.Close())
	require.NoError(t, s.Start(t.Context()))
	<-s.done
	assert.Contains(t, logs.String(), "web API stopped")
}
