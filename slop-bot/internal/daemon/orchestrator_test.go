package daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/orchestrator"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestChatWithFullWorkerPools(t *testing.T) {
	t.Setenv(api.AgentTokenEnv, "inherited")
	b := openBrowser(t, testPaths(t))
	ctx := testwait.Context(t, "the chat's steps")
	_, err := control.Call(ctx, b.cli, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 1, config.KeyMaxLive: 2}})
	require.NoError(t, err)
	var target string
	for _, ticket := range []*api.NewTicket{
		{Title: "normal", Assign: true, Status: "open"},
		{Title: "urgent", Assign: true, Status: "open", Urgent: true, UrgentReason: "broken build"},
	} {
		target = b.file(t, ticket)
		s, err := b.ctl.Next(ctx)
		require.NoError(t, err)
		_, err = s.Await(ctx, fake.RepUser)
		require.NoError(t, err)
		_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
		require.NoError(t, err)
		checkToken(t, ctx, s, true)
	}
	require.Equal(t, 2, b.d.live.Current().Slots())
	c, err := b.d.history.Create(ctx, &conversation.New{Scope: conversation.Scope{Kind: conversation.Ticket, Target: target}, Title: "help", Settings: conversation.Settings{Harness: "codex"}})
	require.NoError(t, err)
	turn, err := b.d.chats.Submit(ctx, ident.UserPrincipal(), orchestrator.Prompt{ConversationID: c.ID, RequestID: "a", Text: "help"})
	require.NoError(t, err)
	s, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	rep, err := s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "help", rep.Text)
	checkToken(t, ctx, s, false)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	select {
	case <-turn.Started():
	case <-turn.Done():
		t.Fatal(turn.Wait())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.NoError(t, turn.Steer(ctx, "b", "status only"))
	rep, err = s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.True(t, rep.MidTurn)
	assert.Len(t, b.dashboard(t).Agents, 2)
	turn.Cancel()
	require.ErrorIs(t, turn.Wait(), context.Canceled)
}

func checkToken(t *testing.T, ctx context.Context, s *fake.Session, worker bool) {
	t.Helper()
	r, err := s.Do(ctx, fake.Command{Cmd: fake.CmdRun, Argv: []string{"sh", "-c", `test -n "$SLOP_BOT_AGENT_TOKEN" && test "$SLOP_BOT_AGENT_TOKEN" != inherited`}})
	require.NoError(t, err)
	assert.Equal(t, worker, r.Code == 0)
	if !worker {
		r, err = s.Do(ctx, fake.Command{Cmd: fake.CmdRun, Argv: []string{"sh", "-c", `test -z "$SLOP_BOT_AGENT_TOKEN"`}})
		require.NoError(t, err)
		assert.Zero(t, r.Code)
	}
}

func TestChatDaemonRestart(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := testwait.Context(t, "the chat's steps")
	c, err := b.d.history.Create(ctx, &conversation.New{Scope: conversation.Scope{Kind: conversation.Global}, Title: "chat", Settings: conversation.Settings{Harness: "codex"}})
	require.NoError(t, err)
	prompt := orchestrator.Prompt{ConversationID: c.ID, RequestID: "1", Text: "question"}
	first, err := b.d.chats.Submit(ctx, ident.UserPrincipal(), prompt)
	require.NoError(t, err)
	s, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	_, err = s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	require.NoError(t, b.stop())
	require.ErrorIs(t, first.Wait(), context.Canceled)
	b = openBrowser(t, p)
	ctx = testwait.Context(t, "the restarted chat's steps")
	prompt.RequestID = "2"
	prompt.Text = "resume"
	next, err := b.d.chats.Submit(ctx, ident.UserPrincipal(), prompt)
	require.NoError(t, err)
	again, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	assert.True(t, again.Resumed)
	assert.Equal(t, s.ID, again.ID)
	rep, err := again.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "resume", rep.Text)
	next.Cancel()
	require.ErrorIs(t, next.Wait(), context.Canceled)
}
