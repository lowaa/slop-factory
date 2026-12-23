package daemon

import (
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebRetention(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	c := b.createChat(t, "private", "global", "")
	before := b.dashboard(t).RetentionGeneration
	preview := func(kind, id string) *pb.PreviewRetentionResponse {
		ctx, info := connect.NewClientContext(ctx)
		r, err := b.PreviewRetention(ctx, &pb.PreviewRetentionRequest{Kind: kind, Id: id})
		require.NoError(t, err)
		assert.Equal(t, "no-store", info.ResponseHeader().Get("Cache-Control"))
		assert.NotContains(t, r.String(), "private")
		return r
	}
	confirm := func(p *pb.PreviewRetentionResponse, action string, early bool) error {
		_, err := b.ConfirmRetention(ctx, &pb.ConfirmRetentionRequest{Token: p.Token, Action: action, ConfirmEarly: early})
		return err
	}
	p := preview("expired", "")
	require.False(t, p.Automatic)
	require.Equal(t, "90 days", p.DefaultWindow)
	require.Equal(t, "within retention", p.Groups[0].Hold)
	require.NoError(t, confirm(p, "enable", false))
	require.NoError(t, b.d.sweep(ctx))
	p = preview("conversation", fmt.Sprint(c.Id))
	require.True(t, p.Automatic)
	require.True(t, p.Groups[0].Early)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(confirm(p, "purge", false)))
	require.Equal(t, c.Id, b.history(t, c.Id).Chat.Id)
	p = preview("conversation", fmt.Sprint(c.Id))
	require.NoError(t, confirm(p, "purge", true))
	assert.NotEqual(t, before, b.dashboard(t).RetentionGeneration)
	assert.Empty(t, preview("expired", "").Groups)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(confirm(p, "purge", true)))
	_, err := b.PreviewRetention(ctx, &pb.PreviewRetentionRequest{})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
