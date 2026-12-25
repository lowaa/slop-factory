package agents

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// noteStores is the event log and the user's inbox: it records what it is
// given, and answers as a test says.
type noteStores struct {
	events    []*state.NewEvent
	notes     []*state.NewMessage
	appendErr error
	queueErr  error
	// stands is EnqueueOnce finding the note already in the inbox.
	stands bool
}

func (s *noteStores) Append(_ context.Context, n *state.NewEvent) (int64, error) {
	s.events = append(s.events, n)
	return int64(len(s.events)), s.appendErr
}

func (s *noteStores) Enqueue(_ context.Context, n *state.NewMessage) (*state.Message, error) {
	s.notes = append(s.notes, n)
	return &state.Message{}, s.queueErr
}

func (s *noteStores) EnqueueOnce(_ context.Context, n *state.NewMessage) (bool, error) {
	s.notes = append(s.notes, n)
	return !s.stands && s.queueErr == nil, s.queueErr
}

func newTestNotifier() (*notifier, *noteStores, *bytes.Buffer) {
	s, logs := &noteStores{}, &bytes.Buffer{}
	return &notifier{events: s, messages: s, logger: slog.New(slog.NewTextHandler(logs, nil))}, s, logs
}

func TestANoteToTheUserIsQueuedThenLoggedAsTold(t *testing.T) {
	t.Parallel()
	for name, tell := range map[string]func(*notifier, context.Context, ident.AgentID, string){
		"told": (*notifier).tellUser, "told once": (*notifier).tellUserOnce,
	} {
		n, s, logs := newTestNotifier()
		tell(n, t.Context(), "a1", "disk is full")
		tell(n, t.Context(), "", "from slop-bot")

		require.Len(t, s.notes, 2, name)
		assert.Equal(t, &state.NewMessage{From: state.AgentParty("a1"), To: state.UserParty, Kind: state.KindSystem, Body: "disk is full"}, s.notes[0], name)
		assert.Equal(t, state.UserParty, s.notes[1].From, name)
		require.Len(t, s.events, 2, name)
		assert.Equal(t, state.EventType(EventUserTold), s.events[0].Type, name)
		assert.Equal(t, ident.AgentID("a1"), s.events[0].Agent, name)
		assert.JSONEq(t, `{"body":"disk is full"}`, string(s.events[0].Payload), name)
		assert.Empty(t, logs.String(), name)
	}
}

func TestANoteThatCouldntBeQueuedIsntLoggedAsTold(t *testing.T) {
	t.Parallel()
	n, s, logs := newTestNotifier()
	s.queueErr = errors.New("busy")
	require.ErrorIs(t, n.queueUserNote(t.Context(), "a1", "x"), s.queueErr)
	require.ErrorIs(t, n.queueUserNoteOnce(t.Context(), "a1", "x"), s.queueErr)
	assert.Empty(t, logs.String(), "the caller has the failure")

	n.tellUser(t.Context(), "a1", "x")
	assert.Contains(t, logs.String(), "telling the user")
	logs.Reset()
	n.tellUserOnce(t.Context(), "a1", "x")
	assert.Contains(t, logs.String(), "telling the user")
	assert.Empty(t, s.events)
}

func TestANoteThatStillStandsIsntLoggedAsToldAgain(t *testing.T) {
	t.Parallel()
	n, s, _ := newTestNotifier()
	s.stands = true
	require.NoError(t, n.queueUserNoteOnce(t.Context(), "a1", "x"))
	assert.Empty(t, s.events)
}

func TestAnEventThatCouldntBeRecordedIsLoggedOrGivenBack(t *testing.T) {
	t.Parallel()
	n, s, logs := newTestNotifier()
	s.appendErr = errors.New("busy")
	require.ErrorIs(t, n.appendEvent(t.Context(), EventSpawned, "a1", "1", nil), s.appendErr)
	assert.Empty(t, logs.String())
	assert.Equal(t, &state.NewEvent{Type: state.EventType(EventSpawned), Agent: "a1", Ticket: "1"}, s.events[0], "no payload, none recorded")

	n.event(t.Context(), EventSpawned, "a1", "1", nil)
	assert.Contains(t, logs.String(), "recording an event")
	assert.Contains(t, logs.String(), "type="+EventSpawned)
}
