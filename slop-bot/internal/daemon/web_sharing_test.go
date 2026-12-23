package daemon

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi/githubtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

func TestWebSharing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	github := githubtest.New(time.Now, "octo/demo")
	b := browserWith(t, testPaths(t), func(d *Daemon, _ *fake.Controller) *registry.Driver {
		d.opts.GitHub = github
		return nil
	})
	id := b.file(t, &api.NewTicket{Title: "first", Body: "in /home/sam/x", Status: "open", Repos: []string{"demo"}})
	assert.Nil(t, b.detail(t, id).Ticket.Share)

	_, err := b.PreviewShare(ctx, connect.NewRequest(&pb.PreviewShareRequest{Id: id}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.ErrorContains(t, err, "/home/sam", "the user is told what to reword")
	_, err = control.Call(ctx, b.cli, api.UpdateTicketRoute, &api.TicketChange{Body: new("fine")}, control.Params(id))
	require.NoError(t, err)

	p, err := b.PreviewShare(ctx, connect.NewRequest(&pb.PreviewShareRequest{Id: id}))
	require.NoError(t, err)
	assert.Equal(t, "octo/demo", p.Msg.Project)
	_, err = b.ShareTicket(ctx, connect.NewRequest(&pb.ShareTicketRequest{Id: id, Approval: "stale"}))
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Empty(t, github.Writes())
	res, err := b.ShareTicket(ctx, connect.NewRequest(&pb.ShareTicketRequest{Id: id, Approval: p.Msg.Approval}))
	require.NoError(t, err)
	assert.False(t, res.Msg.Pending)
	issues := github.Issues("octo/demo")
	require.Len(t, issues, 1)
	assert.Equal(t, p.Msg.Body, issues[0].Body)
	got := b.detail(t, id).Ticket.Share
	require.NotNil(t, got)
	assert.Equal(t, "https://github.com/octo/demo/issues/1", got.Url)
	assert.False(t, got.Elsewhere)

	_, err = b.UnshareTicket(ctx, connect.NewRequest(&pb.UnshareTicketRequest{Id: id}))
	require.NoError(t, err)
	assert.Nil(t, b.detail(t, id).Ticket.Share)
}
