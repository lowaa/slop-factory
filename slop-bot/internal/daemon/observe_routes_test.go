package daemon

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// A transcript's entries are numbered by their place in the whole
// transcript before anything is filtered out, so a follow resumed after a
// position gets exactly what came after it. since keeps unstamped entries;
// tail cuts a first read only.
func TestATranscriptViewNumbersThenFilters(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	es := []transcript.Entry{
		{At: t0, Text: "1"}, {At: t0.Add(time.Minute), Text: "2"}, {Text: "unstamped"}, {At: t0.Add(2 * time.Minute), Text: "3"},
	}
	type got struct {
		pos  int
		text string
	}
	view := func(tq *transcriptQuery, first int, initial bool) []got {
		var out []got
		for _, e := range tq.view(es, first, initial) {
			out = append(out, got{e.Pos, e.Text})
		}
		return out
	}
	assert.Equal(t, []got{{2, "2"}, {3, "unstamped"}, {4, "3"}}, view(&transcriptQuery{since: t0.Add(time.Minute)}, 1, true))
	assert.Equal(t, []got{{3, "unstamped"}, {4, "3"}}, view(&transcriptQuery{tail: 2}, 1, true))
	assert.Len(t, view(&transcriptQuery{tail: 2}, 1, false), 4, "a later read isn't tailed")
	assert.Len(t, view(&transcriptQuery{tail: 9}, 1, true), 4)
	assert.Equal(t, []got{{4, "3"}}, view(&transcriptQuery{after: 3, tail: 1}, 1, true), "a resumed read starts after its position, untailed")
	assert.Equal(t, []got{{2, "2"}, {3, "unstamped"}}, view(&transcriptQuery{before: 4, tail: 2}, 1, true), "the page that ends before a position")
	assert.Equal(t, []got{{7, "unstamped"}, {8, "3"}}, view(&transcriptQuery{after: 6}, 5, false), "a later batch numbers on")
}

// An agent following the event log (as `inbox --follow` does) never sees
// other agents' conversations.
func TestAnAgentSeesOnlyItsOwnConversationEvents(t *testing.T) {
	t.Parallel()
	me := ident.AgentPrincipal("t1-aaaaaa", "1")
	other := &state.Event{Type: "harness.text", Agent: "t2-bbbbbb"}
	mine := &state.Event{Type: "harness.text", Agent: "t1-aaaaaa"}
	queued := &state.Event{Type: "message.queued", Agent: "t2-bbbbbb"}

	assert.Nil(t, visibleTo(me, other))
	assert.NotNil(t, visibleTo(me, mine))
	assert.NotNil(t, visibleTo(me, queued))
	assert.NotNil(t, visibleTo(ident.UserPrincipal(), other), "the user sees everything")
}

// slop-bot releasing an agent it gave up on (a failed start, a crash loop)
// writes no agent.state, only agent.released: a follower must end on it,
// in exactly the failure a user is likely to be watching.
func TestAReleaseEndsAWatch(t *testing.T) {
	t.Parallel()
	released := &state.Event{Type: state.EventType(agents.EventReleased), Agent: "t1-aaaaaa", Payload: []byte(`{"reason":"its harness died 4 times in a row"}`)}
	assert.True(t, endsAgent(released))
}

// A watch is everything the log says about the agent and its ticket, so
// the event that explains a stuck agent (a held or refused ticket, a park,
// a refused merge) is in it; other agents' and other tickets' aren't.
func TestAWatchStreamsEverythingAboutItsAgentAndTicket(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	_, err := d.state.Agents.Create(ctx, &state.NewAgent{
		ID: "t1-aaaaaa", Ticket: "1", Harness: "claude-code", Driver: "stream-json",
		Pool: state.PoolNormal, State: state.StateWorking, TokenHash: control.HashToken("unused"),
	})
	require.NoError(t, err)
	s, err := control.OpenStream(ctx, userClient(p), api.WatchRoute, nil, control.Params("t1-aaaaaa"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	first, err := s.Next()
	require.NoError(t, err)
	require.Equal(t, api.EventWatchStarted, first.Type)

	for _, e := range []*state.NewEvent{
		{Type: state.EventType(api.EventHeld), Ticket: "1"},
		{Type: state.EventType(api.EventHeld), Ticket: "2"},
		{Type: state.EventType(api.EventParked), Agent: "t2-bbbbbb", Ticket: "2"},
		{Type: state.EventType(api.EventParked), Agent: "t1-aaaaaa", Ticket: "1"},
		{Type: state.EventType(api.EventMergeRefused), Agent: "t1-aaaaaa", Ticket: "1"},
		{Type: state.EventType(api.EventFinished), Agent: "t1-aaaaaa", Ticket: "1"},
	} {
		_, err := d.state.Events.Append(ctx, e)
		require.NoError(t, err)
	}
	var got []api.EventType
	for {
		ev, err := s.Next()
		if err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
		got = append(got, ev.Type)
	}
	assert.Equal(t, []api.EventType{api.EventHeld, api.EventParked, api.EventMergeRefused, api.EventFinished}, got)
}
