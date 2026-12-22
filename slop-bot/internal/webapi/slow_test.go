package webapi

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

// Force the TCP deadline into the past after the first flush. This
// exercises a blocked client's write failure without filling OS buffers.
type expiringWriter struct {
	http.ResponseWriter
	flushed bool
	renewed bool
}

func (w *expiringWriter) SetWriteDeadline(d time.Time) error {
	if w.flushed {
		w.renewed = !d.IsZero()
		d = time.Unix(1, 0)
	}
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(d)
}

func (w *expiringWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
	w.flushed = true
}

func TestSlowStreamReleasesHandler(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	db := state.New(sqlitextest.Open(t, state.Migrations()), clock.Real{})
	defer func() { _ = db.Close() }()
	srv, err := Listen(t.Context(), &config.Web{Enabled: true, Listen: "127.0.0.1:0"}, &feed{}, logger)
	require.NoError(t, err)
	srv.Reads.Events = db.Events
	released := make(chan bool, 1)
	next := srv.http.Handler

	srv.http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slow := &expiringWriter{ResponseWriter: w}
		next.ServeHTTP(slow, r)
		released <- slow.renewed
	})
	require.NoError(t, srv.Start(t.Context()))
	defer func() { _ = srv.Stop(context.Background()) }()
	base := "http://" + srv.Addr()
	client := &http.Client{Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	rpc := webv1connect.NewWebServiceClient(client, base+"/api")
	req := connect.NewRequest(&pb.FollowActivityRequest{})
	req.Header().Set("Origin", base)
	ctx := testwait.Context(t, "the server to release the slow client")
	stream, err := rpc.FollowActivity(ctx, req)
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()
	require.True(t, stream.Receive())
	_, err = db.Events.Append(ctx, &state.NewEvent{Type: "agent.state"})
	require.NoError(t, err)
	renewed, _ := testwait.Recv(t, "the server to release the slow client", released)
	require.NoError(t, ctx.Err(), "the client's giving up released it, not the server")
	assert.True(t, renewed)
	assert.False(t, stream.Receive())
	assert.Error(t, stream.Err())
}
