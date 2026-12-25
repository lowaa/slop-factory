package retention_test

import (
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) chats() *conversation.Service {
	s, err := conversation.Open(f.t.Context(), f.p, f.clk, slog.New(slog.DiscardHandler))
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = s.Close() })
	return s
}

func (f *fixture) chat(s *conversation.Service, kind, target string) int64 {
	c, err := s.Create(f.t.Context(), &conversation.New{Scope: conversation.Scope{Kind: kind, Target: target}, Title: "private", Settings: conversation.Settings{Harness: "fake"}})
	require.NoError(f.t, err)
	return c.ID
}

func TestStandaloneActivity(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	assert.Empty(t, f.preview().Standalone)
	assert.NoFileExists(t, f.p.ConversationsDB())
	s := f.chats()
	a := f.chat(s, conversation.Global, "")
	b := f.chat(s, conversation.Repository, "example")
	f.clk.Advance(89 * day)
	m := &conversation.Send{Role: "user", RequestID: "1", Body: "private"}
	_, _, err := s.Append(ctx, a, m)
	require.NoError(t, err)
	deadline := f.clk.Now().Add(90 * day)
	f.clk.Advance(90*day - time.Nanosecond)
	require.NoError(t, s.Update(ctx, b, &conversation.Change{Pinned: new(true), Archived: new(true)}))
	require.NoError(t, s.Update(ctx, a, &conversation.Change{Title: new("updated")}))
	_, _, err = s.Append(ctx, a, m)
	require.NoError(t, err)
	rows := f.preview().Standalone
	require.Len(t, rows, 2)
	assert.Equal(t, deadline, rows[0].Deadline)
	assert.False(t, rows[0].Eligible)
	assert.EqualValues(t, 1, rows[0].Records["conversation_messages"])
	assert.Equal(t, "pinned conversation", rows[1].Hold)
	f.clk.Advance(time.Nanosecond)
	require.NoError(t, s.Update(ctx, b, &conversation.Change{Pinned: new(false)}))
	for _, g := range f.preview().Standalone {
		assert.True(t, g.Eligible)
	}
	require.NoError(t, s.Update(ctx, b, &conversation.Change{Live: new(true)}))
	assert.Equal(t, "live conversation", f.preview().Standalone[1].Hold)
	f.cfg.Retention.Default = 0
	assert.Equal(t, "indefinite", f.preview().Standalone[0].Hold)
}

func TestLinkedConversationHolds(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	s := f.chats()
	id := f.create()
	a := f.chat(s, conversation.Ticket, string(id))
	b := f.chat(s, conversation.Ticket, string(id))
	f.chat(s, conversation.Ticket, "missing")
	f.clk.Advance(100 * day)
	assert.Equal(t, "active", f.preview().Tickets[0].Hold)
	f.move(id, tickets.StatusCancelled)
	deadline := f.clk.Now().Add(90 * day)
	f.clk.Advance(90 * day)
	for _, chat := range []int64{a, b} {
		_, _, err := s.Append(ctx, chat, &conversation.Send{Role: "user", RequestID: "1", Body: "private"})
		require.NoError(t, err)
	}
	require.NoError(t, s.Update(ctx, a, &conversation.Change{Pinned: new(true)}))
	plan := f.preview()
	assert.Empty(t, plan.Standalone)
	require.Len(t, plan.Tickets, 2)
	assert.Equal(t, "missing ticket", plan.Tickets[1].Hold)
	g := plan.Tickets[0]
	assert.EqualValues(t, 2, g.Records["conversations"])
	assert.EqualValues(t, 2, g.Records["conversation_messages"], "the messages of every chat on the ticket")
	assert.Equal(t, deadline, g.Deadline)
	assert.Equal(t, "pinned conversation", g.Hold)
	require.NoError(t, s.Update(ctx, b, &conversation.Change{Live: new(true)}))
	require.NoError(t, s.Update(ctx, a, &conversation.Change{Pinned: new(false)}))
	assert.Equal(t, "live conversation", f.preview().Tickets[0].Hold)
	require.NoError(t, s.Update(ctx, b, &conversation.Change{Live: new(false)}))
	assert.True(t, f.preview().Tickets[0].Eligible)
}

func TestIncompatibleConversationDatabase(t *testing.T) {
	t.Parallel()
	f := setup(t)
	require.NoError(t, os.WriteFile(f.p.ConversationsDB(), []byte("invalid"), 0600))
	_, err := retention.Inspect(t.Context(), f.p, f.cfg, f.clk.Now())
	require.ErrorContains(t, err, "reading conversations")
}
