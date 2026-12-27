package state_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
)

func permission(id string) *state.Permission {
	return &state.Permission{
		RequestID: id, Tool: "Bash", Input: json.RawMessage(`{"command":"rm -rf build"}`), Cwd: "/work", Reason: "clean",
	}
}

func TestAPermissionAskKeepsTheWholeRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission("req-1")})
	require.NoError(t, err)

	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, permission("req-1"), open[0].Permission)
	got, err := f.Messages.GetAsk(ctx, ask.ID)
	require.NoError(t, err)
	assert.Equal(t, permission("req-1"), got.Permission)
	found, err := f.Messages.OpenPermissionAsk(ctx, "a1", "req-1")
	require.NoError(t, err)
	assert.Equal(t, ask.ID, found.ID)
	_, err = f.Messages.OpenPermissionAsk(ctx, "a1", "req-2")
	require.ErrorIs(t, err, state.ErrNoAsk)
	_, err = f.Messages.GetAsk(ctx, ask.ID+100)
	require.ErrorIs(t, err, state.ErrNoAsk)
}

func TestAPlainAnswerLeavesPermissionAsksOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "which?"})
	require.NoError(t, err)
	perm, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission("req-1")})
	require.NoError(t, err)

	_, n, err := f.Messages.Answer(ctx, &state.NewMessage{From: state.UserParty, To: "a1", Body: "the first"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "only the question")
	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, perm.ID, open[0].ID)
}

func TestAPermissionAskClosesOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	question, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "which?"})
	require.NoError(t, err)
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission("req-1")})
	require.NoError(t, err)

	f.clock.Advance(time.Minute)
	closed, err := f.Messages.ClosePermissionAsk(ctx, ask.ID, "allowed by the user")
	require.NoError(t, err)
	assert.True(t, closed)
	closed, err = f.Messages.ClosePermissionAsk(ctx, ask.ID, "denied by the user")
	require.NoError(t, err)
	assert.False(t, closed, "the second close changes nothing")
	got, err := f.Messages.GetAsk(ctx, ask.ID)
	require.NoError(t, err)
	assert.Equal(t, "allowed by the user", got.ClosedNote)
	require.NotNil(t, got.ClosedAt)
	assert.Equal(t, t0.Add(time.Minute), *got.ClosedAt)

	closed, err = f.Messages.ClosePermissionAsk(ctx, question.ID, "x")
	require.NoError(t, err)
	assert.False(t, closed, "a question isn't closed this way")
}

// The harness says that a request it was given an answer to is over, and may
// be heard before the answer is recorded.
func TestTheUsersAnswerToAPermissionAskIsWhatItClosedWith(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	question, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "which?"})
	require.NoError(t, err)
	for request, closedFirst := range map[string]bool{"req-1": false, "req-2": true} {
		ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission(request)})
		require.NoError(t, err)
		at := f.clock.Now()
		if closedFirst {
			_, err = f.Messages.ClosePermissionAsk(ctx, ask.ID, "answered")
			require.NoError(t, err)
			f.clock.Advance(time.Minute)
		}
		require.NoError(t, f.Messages.AnswerPermissionAsk(ctx, ask.ID, "denied by the user: use make clean"))
		got, err := f.Messages.GetAsk(ctx, ask.ID)
		require.NoError(t, err)
		assert.Equal(t, "denied by the user: use make clean", got.ClosedNote, request)
		require.NotNil(t, got.ClosedAt, request)
		assert.Equal(t, at, *got.ClosedAt, request)
	}

	require.NoError(t, f.Messages.AnswerPermissionAsk(ctx, question.ID, "x"))
	got, err := f.Messages.GetAsk(ctx, question.ID)
	require.NoError(t, err)
	assert.Nil(t, got.ClosedAt, "a question isn't answered this way")
}

func TestClosingAnAgentsPermissionAsks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1", "a2")
	_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "which?"})
	require.NoError(t, err)
	for _, id := range []string{"req-1", "req-2"} {
		_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission(id)})
		require.NoError(t, err)
	}
	_, err = f.Messages.Ask(ctx, &state.NewAsk{From: "a2", Question: "may it run?", Permission: permission("req-3")})
	require.NoError(t, err)

	n, err := f.Messages.ClosePermissionAsksOf(ctx, "a1", "the session ended")
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	open, err := f.Messages.OpenAsks(ctx)
	require.NoError(t, err)
	require.Len(t, open, 2)
	assert.Nil(t, open[0].Permission, "a1's question stays")
	assert.Equal(t, "req-3", open[1].Permission.RequestID, "a2's stays")
}

// A session taken back after a restart keeps the asks for the requests it
// still has pending; the rest went with the old daemon.
func TestClosingAnAgentsPermissionAsksKeepsThoseStillPending(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	for _, id := range []string{"req-1", "req-2", "req-3"} {
		_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission(id)})
		require.NoError(t, err)
	}
	n, err := f.Messages.ClosePermissionAsksOf(ctx, "a1", "gone", "req-1", "req-3")
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	for id, open := range map[string]bool{"req-1": true, "req-2": false, "req-3": true} {
		_, err := f.Messages.OpenPermissionAsk(ctx, "a1", id)
		assert.Equal(t, open, err == nil, id)
	}
}

func TestAPermissionAskNeedsItsRequestID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.askers(t, "a1")
	_, err := f.Messages.Ask(context.Background(), &state.NewAsk{From: "a1", Question: "?", Permission: &state.Permission{Tool: "Bash"}})
	require.Error(t, err)
}

// A failed write is reported with what it was doing, and an ask whose
// question can't be written isn't recorded.
func TestPermissionAskWritesReportAFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.askers(t, "a1")
	ask, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "may it run?", Permission: permission("req-1")})
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_ask_updates BEFORE UPDATE ON asks
		BEGIN SELECT RAISE(ABORT, 'ask updates refused'); END`))
	require.NoError(t, sqlitextest.Exec(t, f.db, `CREATE TRIGGER no_message_updates BEFORE UPDATE ON messages
		BEGIN SELECT RAISE(ABORT, 'message updates refused'); END`))

	_, err = f.Messages.ClosePermissionAsk(ctx, ask.ID, "denied")
	assert.ErrorContains(t, err, "ask updates refused")
	_, err = f.Messages.ClosePermissionAsksOf(ctx, "a1", "gone")
	assert.ErrorContains(t, err, "ask updates refused")

	_, err = f.Messages.Ask(ctx, &state.NewAsk{
		From: "a1", Permission: permission("req-2"), Render: func(id int64) string { return "ask " + strconv.FormatInt(id, 10) },
	})
	assert.ErrorContains(t, err, "message updates refused")
	_, err = f.Messages.OpenPermissionAsk(ctx, "a1", "req-2")
	require.ErrorIs(t, err, state.ErrNoAsk, "rolled back with its question")
}
