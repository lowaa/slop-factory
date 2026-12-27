package agents

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var briefAt = time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)

// fullHandover has one of everything a handover carries.
func fullHandover() *handover {
	return &handover{
		From: &state.Agent{ID: "t7-aaaa", Harness: "claude-code", Model: "claude-opus-5-5", Effort: "high",
			ProgressNote: "exporter written, tests next"},
		Ticket: &tickets.Ticket{ID: "7", Status: tickets.StatusDiscussion, Comments: []tickets.Comment{
			{Author: ident.AgentPrincipal("t7-aaaa", "7"), Body: "Decided: CSV first.\n", CreatedAt: briefAt},
			{Author: ident.UserPrincipal(), Body: "Agreed.", CreatedAt: briefAt.Add(time.Hour)},
		}},
		Asks: []*state.Ask{
			{Message: state.Message{ID: 41, Body: "CSV or XLSX?"}, Options: []string{"CSV", "XLSX"}, Recommendation: "CSV"},
			{Message: state.Message{ID: 42, Body: "Keep the\nold flag?"}},
		},
		Reviews: []state.Review{{Repo: "app", URL: "https://github.com/o/app/pull/9", State: "open", Branch: "slop-bot/t7/work"}},
		Worktrees: []handedWorktree{
			{Repo: "app", Path: "/ws/t7-app", Primary: true, Desc: &worktree.Description{
				Branch: "slop-bot/t7/work", Base: "origin/main",
				Ahead: []string{"b2 Add the exporter's tests", "a1 Add the exporter"}, AheadCount: 2,
				Changes: []string{" M export.go", "?? notes.md"}, ChangeCount: 25,
			}},
			{Repo: "lib", Path: "/ws/t7-lib", Desc: &worktree.Description{Base: "origin/main"}},
			{Repo: "gone", Path: "/ws/t7-gone", Err: errors.New("not a git repository")},
		},
		Steps: lastSteps([]transcript.Entry{
			{Kind: transcript.User, Text: "the kick-off"},
			{Kind: transcript.Assistant, Text: "I'll start with the exporter.\nThen its tests."},
			{Kind: transcript.ToolCall, Tool: "Bash", Text: "go test\n  ./export/..."},
			{Kind: transcript.ToolResult, Text: "ok"},
			{Kind: transcript.Assistant, Text: "Tests pass."},
		}),
	}
}

// The brief as a whole, for a reader to judge: `go test ./internal/agents
// -run HandoverBrief -update` rewrites testdata/TestTheHandoverBrief*.golden.
func TestTheHandoverBrief(t *testing.T) {
	t.Parallel()
	golden.RequireEqual(t, []byte(fullHandover().brief()+"\n"))
}

// With nothing to hand over but the agent itself, the brief says so, and
// says no more.
func TestTheHandoverBriefOfAnAgentThatLeftNothing(t *testing.T) {
	t.Parallel()
	h := &handover{From: &state.Agent{ID: "t7-aaaa", Harness: "codex"}, Ticket: &tickets.Ticket{ID: "7", Status: tickets.StatusOpen}}
	golden.RequireEqual(t, []byte(h.brief()+"\n"))
	h.StepsErr = transcript.ErrNotFound
	assert.Contains(t, h.brief(), "Its transcript couldn't be read")
}

// The excerpt is the last steps, each cut short: a long transcript doesn't
// make a long brief.
func TestTheExcerptIsTheLastStepsCut(t *testing.T) {
	t.Parallel()
	var entries []transcript.Entry
	for range excerptSteps + 5 {
		entries = append(entries, transcript.Entry{Kind: transcript.ToolCall, Tool: "Bash", Text: string(make([]byte, 400))})
	}
	entries = append(entries, transcript.Entry{Kind: transcript.Assistant, Text: string(make([]byte, 2000))})
	steps := lastSteps(entries)
	assert.Len(t, steps, excerptSteps)
	assert.Equal(t, transcript.Assistant, steps[len(steps)-1].Kind)
	assert.Len(t, steps[len(steps)-1].Text, excerptSaidBytes)
	assert.Positive(t, steps[0].Truncated)
	h := fullHandover()
	h.Steps = steps
	h.Worktrees[0].Desc.Base = ""
	text := h.brief()
	assert.Equal(t, excerptSteps, strings.Count(text, " …"))
	assert.Contains(t, text, "no default branch to count commits from")
	h.Worktrees[0].Desc.BaseErr = worktree.ErrNoDefaultBranch
	text = h.brief()
	assert.NotContains(t, text, "no default branch to count commits from")
	assert.Contains(t, text, "commits ahead unknown, as its default branch can't be read: "+worktree.ErrNoDefaultBranch.Error())
}

// A moved ticket's next agent is told where the ticket stands, which a
// fresh one never meets: in progress, blocked mid-work, or in discussion.
func TestTheKickoffOfAMovedTicketSaysWhereItStands(t *testing.T) {
	t.Parallel()
	blockers := []tickets.TicketRef{{ID: "3"}}
	for _, tc := range []struct {
		status  tickets.Status
		blocked []tickets.TicketRef
		want    string
	}{
		{tickets.StatusInProgress, nil, "It is in progress: carry on with the work"},
		{tickets.StatusInProgress, blockers, "It is in progress, and blocked by 3:"},
		{tickets.StatusDiscussion, nil, "It is in discussion: the user has a decision on it to make."},
	} {
		got := kickoff(&tickets.Ticket{ID: "7", Title: "t", Status: tc.status, BlockedBy: tc.blocked})
		assert.Contains(t, got, tc.want, tc.status)
	}
}

// No start may treat an unreadable history as a fresh ticket. Once a
// predecessor is known, even an incomplete brief must identify it.
func TestMoveWithAnUnreadableStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	m.opts.Transcripts = &heldRetain{}
	from, err := m.opts.State.Agents.Get(ctx, a.id)
	require.NoError(t, err)
	require.NoError(t, m.opts.State.Close())

	ticket := &tickets.Ticket{ID: a.ticket}
	_, err = m.movedFrom(ctx, ticket.ID)
	require.Error(t, err)
	require.Error(t, m.spawnAgent(ctx, nil, ticket, state.PoolNormal))
	_, err = m.Move(ctx, ident.UserPrincipal(), &MoveRequest{Ticket: a.ticket, Spec: tickets.AgentSpec{Harness: "codex"}})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoLiveAgent)

	brief := m.takeOver(ctx, from, "a2", ticket, nil)
	assert.Contains(t, brief, "Agent a1 worked it on claude-code")
	assert.Contains(t, brief, "Its transcript couldn't be read")
	assert.NotContains(t, brief, "They are asked again")
}

func TestHandoverDoesNotPromiseAnswersForAnAskItCouldNotReopen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	_, err := m.opts.State.Messages.Ask(ctx, &state.NewAsk{From: a.id, Question: "Proceed?"})
	require.NoError(t, err)
	_, err = m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone})
	require.NoError(t, err)
	closed, err := m.opts.State.Messages.ClosedByEnd(ctx, a.id)
	require.NoError(t, err)
	require.Len(t, closed, 1)
	assert.Empty(t, m.askAgain(ctx, a.id, "missing"))
}

func TestMoveRequiresAnAgentTheDaemonControls(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := storedAgent(t)
	m := a.mgr()
	_, err := m.Move(ctx, ident.UserPrincipal(), &MoveRequest{Ticket: a.ticket, Spec: tickets.AgentSpec{Harness: "codex"}})
	require.ErrorIs(t, err, ErrNotMovable)
	_, err = m.opts.State.Agents.SetState(ctx, &state.Transition{Agent: a.id, To: state.StateDone})
	require.NoError(t, err)
	err = m.opts.State.Agents.SetMovedTo(ctx, a.id, state.MoveTarget{Harness: "codex"})
	require.ErrorIs(t, notMovableIfEnded(a.id, err), ErrNoLiveAgent)
}

func TestOnlyWhatReaddressMovesCountsForATakeover(t *testing.T) {
	t.Parallel()
	assert.True(t, takesOverMessages([]state.Message{{Kind: state.KindTell}}))
	assert.True(t, takesOverMessages([]state.Message{{Kind: state.KindAnswer}}))
	assert.True(t, takesOverMessages([]state.Message{{Kind: state.KindSystem, FollowsTicket: true}}))
	assert.False(t, takesOverMessages(nil))
	assert.False(t, takesOverMessages([]state.Message{{Kind: state.KindNudge}, {Kind: state.KindSystem}}))
	assert.False(t, takesOverMessages([]state.Message{{Kind: state.KindAsk}}))
}
