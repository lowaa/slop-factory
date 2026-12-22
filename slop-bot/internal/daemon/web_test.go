package daemon

import (
	"context"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
)

func TestWebPortConflictAndDisabled(t *testing.T) {
	t.Parallel()
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = busy.Close() })
	p := testPaths(t)
	d := newDaemon(t, p)
	d.opts.Config.Web = config.Web{Enabled: true, Listen: busy.Addr().String()}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	select {
	case <-d.Ready():
		t.Fatal("web listener silently disabled or changed address")
	case err := <-done:
		require.ErrorIs(t, err, syscall.EADDRINUSE)
	}
	d = newDaemon(t, p)
	d.opts.Config.Web.Listen = busy.Addr().String()
	run(t, d, p)
	assert.Empty(t, d.web.Addr())
	_, err = control.Call(t.Context(), userClient(p), api.HealthRoute, nil)
	require.NoError(t, err)
}

func TestWebAndPrivateControl(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	d.opts.Config.Web = config.Web{Enabled: true, Listen: "127.0.0.1:0"}
	stop := run(t, d, p)
	addr := d.web.Addr()
	require.NotEmpty(t, addr)
	base := "http://" + addr
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	rpc := webv1connect.NewWebServiceClient(client, base+"/api")
	req := connect.NewRequest(&webv1.GetCapabilitiesRequest{})
	req.Header().Set("Origin", base)
	result, err := rpc.GetCapabilities(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, result.Msg.GetHealthy())
	assert.False(t, result.Msg.GetExposed())
	h, err := control.Call(t.Context(), userClient(p), api.HealthRoute, nil)
	require.NoError(t, err)
	assert.Equal(t, p.Socket(), h.Socket)
	raw, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+api.HealthRoute.RPC.Procedure(), strings.NewReader("{}"))
	require.NoError(t, err)
	raw.Header.Set("Content-Type", "application/json")
	response, err := client.Do(raw)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	assert.Equal(t, http.StatusNotFound, response.StatusCode)
	require.NoError(t, stop())
	again, err := net.Listen("tcp4", addr)
	require.NoError(t, err)
	require.NoError(t, again.Close())
}
