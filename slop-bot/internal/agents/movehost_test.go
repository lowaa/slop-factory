package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (f *fixture) moveOff(ticket ident.TicketID, wip bool) (*api.MovedOffHost, error) {
	f.t.Helper()
	return f.mgr.MoveOffHost(f.ctx(), ident.UserPrincipal(), &agents.HostMoveRequest{Ticket: ticket, WIP: wip})
}

func (f *fixture) drained() {
	f.t.Helper()
	f.drain(0)
	f.await(hostDrained, nil)
}

// pausedAtWork is an agent of a ticket in progress that asked something,
// paused by a drain.
func (f *fixture) pausedAtWork() (*tickets.Ticket, ident.Principal) {
	f.t.Helper()
	s, tk, p := f.openAndStarted("Add export")
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdText, Text: "I wrote the exporter."})
		_, err := f.mgr.Ask(f.ctx(), p, "CSV or XLSX?", []string{"CSV", "XLSX"}, "CSV")
		require.NoError(f.t, err)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	require.NoError(f.t, f.state.Agents.SetProgressNote(f.ctx(), p.Agent, "exporter written, tests next"))
	f.drained()
	return f.ticket(tk.ID), p
}

// requireStayed is that nothing of a ticket refused a move has changed.
func (f *fixture) requireStayed(before *tickets.Ticket, agent ident.AgentID) {
	f.t.Helper()
	// An end the refusal gave it all the same would clean up its worktrees.
	f.mgr.Handled(f.ctx(), agent)
	now := f.ticket(before.ID)
	assert.Equal(f.t, machine, now.ClaimedBy)
	assert.Equal(f.t, before.Status, now.Status)
	assert.Len(f.t, now.Comments, len(before.Comments))
	assert.Equal(f.t, agent, f.agentFor(before.ID).ID, "its agent is still there")
	assert.Empty(f.t, f.wts.cleanups.all())
}

func TestAMoveOffTheHostLetsATicketGoWithItsHandover(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	_, err := f.mgr.TellAll(f.ctx(), ident.UserPrincipal(), "use tabs")
	require.NoError(t, err)

	got, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	branch := "slop-bot/t" + string(tk.ID) + "/work"
	assert.Equal(t, &api.MovedOffHost{Agent: string(p.Agent), Pushed: []api.PushedBranch{{Repo: "app", Branch: branch}}}, got)

	now := f.ticket(tk.ID)
	assert.Empty(t, now.ClaimedBy)
	assert.Equal(t, tickets.StatusOpen, now.Status, "for another host's scheduler to start")
	note := now.Comments[len(now.Comments)-1]
	assert.Equal(t, p, note.Author, "an agent's words aren't the user's")
	for _, want := range []string{
		"## Handover from host den", "Agent " + string(p.Agent), `"exporter written, tests next"`,
		"git switch -C " + branch + " origin/" + branch,
		"- CSV or XLSX? (options: CSV; XLSX; recommended: CSV)", "From the user, ", ":\n\n> use tabs", "- said: > I wrote the exporter.",
	} {
		assert.Contains(t, note.Body, want)
	}
	f.noLiveAgent(tk.ID)
	assert.Equal(t, []ident.TicketID{tk.ID}, f.wts.cleanups.all())
	ev := f.await(string(api.EventMovedOffHost), nil)
	var said api.MovedOffHostPayload
	require.NoError(t, json.Unmarshal(ev.Payload, &said))
	assert.Equal(t, got.Pushed, said.Pushed)
	assert.Zero(t, f.openAsks(p.Agent))

	_, err = f.moveOff(tk.ID, false)
	require.ErrorIs(t, err, agents.ErrNoLiveAgent)
}

// Drained agents mostly wait on the user, so the answer is often what comes
// next: it goes with the question it closed.
func TestAMoveOffTheHostKeepsAnAnswerWithItsQuestion(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	f.tell(p.Agent, "CSV")
	_, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	comments := f.ticket(tk.ID).Comments
	note := comments[len(comments)-1].Body
	assert.Contains(t, note, ", answering:\n\n- CSV or XLSX? (options: CSV; XLSX; recommended: CSV)\n\n> CSV\n")
	assert.NotContains(t, note, "unanswered questions")
}

// The agent doesn't come back, for the uncordon or a restart; and once
// another host has the ticket, nothing here starts on it.
func TestAMovedOffAgentStaysGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, _ := f.pausedAtWork()
	_, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	f.quiet()
	f.claimFromAttic(tk.ID)
	f.restartWith(nil)
	f.uncordon()
	f.await(hostUncordoned, nil)
	f.quiet()
	assert.Equal(t, attic, f.ticket(tk.ID).ClaimedBy)
}

// Nobody else took it, and the host is back: it is this one's to start
// again, afresh, told what its last agent left.
func TestATicketNoOtherHostTookStartsHereAfreshWithItsHandover(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	_, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	f.uncordon()
	f.await(agents.EventSpawned, heldFor(tk.ID))
	s := f.session()
	assert.False(t, s.Resumed)
	kick := f.user(s).Text
	assert.Contains(t, kick, "worked on another host before")
	assert.Contains(t, kick, "> ## Handover from host den")
	assert.NotEqual(t, p.Agent, f.agentFor(tk.ID).ID)
}

func TestAMoveOffTheHostIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("by an agent", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML)
		_, err := f.mgr.MoveOffHost(f.ctx(), ident.AgentPrincipal("t1-a", "1"), &agents.HostMoveRequest{Ticket: "1"})
		require.ErrorIs(t, err, agents.ErrUserOnly)
	})
	t.Run("with no other host", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, "")
		f.drained()
		_, err := f.moveOff("1", false)
		require.ErrorIs(t, err, agents.ErrStaysHere)
		assert.ErrorContains(t, err, "no other host")
	})
	t.Run("of a host not draining", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML)
		_, p := f.waitingAgent("t", nil)
		for range 2 {
			_, err := f.moveOff(p.Ticket, false)
			require.ErrorIs(t, err, agents.ErrStaysHere)
			assert.ErrorContains(t, err, "slop-bot drain")
			f.cordon()
		}
	})
	t.Run("of an agent still in its turn", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML)
		_, a := f.working("t")
		f.drain(0)
		_, err := f.moveOff(a.Ticket, false)
		require.ErrorIs(t, err, agents.ErrNotMovable)
		assert.Equal(t, machine, f.ticket(a.Ticket).ClaimedBy)
		assert.Empty(t, f.wts.published.all())
	})
	t.Run("of another host's ticket", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, sharedYAML)
		tk := f.file("theirs", needing("host:attic"))
		f.claimFromAttic(tk.ID)
		f.drained()
		_, err := f.moveOff(tk.ID, false)
		require.ErrorIs(t, err, hosts.ErrElsewhere)
	})
	for _, tc := range []struct {
		name, says string
		do         func(f *fixture, tk *tickets.Ticket, p ident.Principal)
	}{
		{"in discussion", "in discussion", func(f *fixture, tk *tickets.Ticket, _ ident.Principal) {
			f.setStatus(tk.ID, tickets.StatusDiscussion)
		}},
		{"pinned here", "pinned to this host (host:den)", func(f *fixture, tk *tickets.Ticket, _ ident.Principal) {
			_, err := f.tickets.Update(f.ctx(), ident.UserPrincipal(), tk.ID, &tickets.TicketChange{Needs: &[]string{"host:den"}})
			require.NoError(f.t, err)
		}},
		{"in the team workflow", "team workflow", func(f *fixture, tk *tickets.Ticket, _ ident.Principal) {
			_, err := f.tickets.ImportWorkflow(f.ctx(), ident.UserPrincipal(), &tickets.Workflow{
				Ticket: tk.ID, Stage: tickets.StageDevWorking, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
			})
			require.NoError(f.t, err)
		}},
		{"with files waiting for it", "has files", func(f *fixture, tk *tickets.Ticket, p ident.Principal) {
			_, err := f.state.Messages.Enqueue(f.ctx(), &state.NewMessage{From: state.UserParty, To: state.AgentParty(p.Agent), Kind: state.KindTell,
				Body: "see this", Files: &state.MessageFiles{Ticket: tk.ID, Refs: []harness.FileRef{{RevisionID: "11d0cf35-7388-4cbc-8ba4-84874791a006"}}}})
			require.NoError(f.t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sharedYAML)
			tk, p := f.pausedAtWork()
			tc.do(f, tk, p)
			before := f.ticket(tk.ID)
			_, err := f.moveOff(tk.ID, true)
			require.ErrorIs(t, err, agents.ErrStaysHere)
			require.ErrorContains(t, err, tc.says)
			assert.Empty(t, f.wts.published.all(), "refused before anything is pushed")
			f.requireStayed(before, p.Agent)
		})
	}
}

func TestATicketWhoseWorkWouldBeLostStays(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	f.wts.publish = func(wip bool) (*worktree.Published, error) {
		if wip {
			return &worktree.Published{}, nil
		}
		return &worktree.Published{Kept: []worktree.Reason{{Kind: worktree.Uncommitted, Detail: "2 files with uncommitted changes"}}}, nil
	}
	_, err := f.moveOff(tk.ID, false)
	require.ErrorIs(t, err, agents.ErrStaysHere)
	require.ErrorContains(t, err, "2 files with uncommitted changes (--wip commits and pushes it)")
	f.requireStayed(tk, p.Agent)

	_, err = f.moveOff(tk.ID, true)
	require.NoError(t, err)
	assert.Empty(t, f.ticket(tk.ID).ClaimedBy)
}

// Each step before the claim is let go leaves the ticket here when it fails,
// and the move can be tried again.
func TestAMoveOffTheHostThatFailsMovesNothing(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	for _, tc := range []struct {
		name string
		fail func(f *fixture, id ident.TicketID)
		heal func(f *fixture, id ident.TicketID)
	}{
		{"the push", func(f *fixture, _ ident.TicketID) {
			f.wts.publish = func(bool) (*worktree.Published, error) { return nil, boom }
		}, func(f *fixture, _ ident.TicketID) { f.wts.publish = nil }},
		{"the handover", func(f *fixture, id ident.TicketID) { f.racing.failComments(id, boom) },
			func(f *fixture, id ident.TicketID) { f.racing.failComments(id, nil) }},
		{"the release", func(f *fixture, _ ident.TicketID) { f.racing.failRelease(boom) },
			func(f *fixture, _ ident.TicketID) { f.racing.failRelease(nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sharedYAML)
			tk, p := f.pausedAtWork()
			tc.fail(f, tk.ID)
			_, err := f.moveOff(tk.ID, false)
			require.ErrorIs(t, err, boom)
			now := f.ticket(tk.ID)
			assert.Equal(t, machine, now.ClaimedBy)
			assert.Equal(t, tickets.StatusInProgress, now.Status)
			assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID)
			tc.heal(f, tk.ID)
			_, err = f.moveOff(tk.ID, false)
			require.NoError(t, err)
		})
	}
}

// The claim is let go but the ticket can't be reopened: no host would start
// it, so this one takes it back, its agent still paused.
func TestATicketLetGoButNotReopenedIsTakenBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	_, heal := f.racing.updatesAway(tk.ID)
	_, err := f.moveOff(tk.ID, false)
	require.ErrorContains(t, err, "reopening ticket")
	heal()
	require.NoError(t, f.mgr.Sync(f.ctx(), tk.ID))
	assert.Equal(t, machine, f.ticket(tk.ID).ClaimedBy)
	assert.Equal(t, p.Agent, f.agentFor(tk.ID).ID)
	_, err = f.moveOff(tk.ID, false)
	require.NoError(t, err)
}

// An uncordon while the branches are pushed doesn't resume the agent, though
// a message waits for it: it would work a ticket about to be let go.
func TestAnUncordonDuringAMoveDoesNotResumeTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	f.tell(p.Agent, "carry on")
	f.wts.publish = func(bool) (*worktree.Published, error) {
		if _, err := f.mgr.Uncordon(context.Background(), ident.UserPrincipal()); err != nil {
			return nil, err
		}
		return &worktree.Published{}, f.mgr.SchedulerPass(context.Background())
	}
	_, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	assert.Zero(t, f.count(ofType(p.Agent, agents.EventResumed)))
	f.await(agents.EventFinished, ofType(p.Agent, agents.EventFinished))
}

// One that comes once the handover is posted isn't on it, and isn't lost.
func TestAMessageThatMissesTheHandoverIsToldToTheUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sharedYAML)
	tk, p := f.pausedAtWork()
	f.racing.onRelease(func() {
		_, err := f.state.Messages.Enqueue(context.Background(), &state.NewMessage{From: state.UserParty, To: state.AgentParty(p.Agent), Kind: state.KindTell, Body: "one more thing"})
		assert.NoError(t, err)
	})
	_, err := f.moveOff(tk.ID, false)
	require.NoError(t, err)
	f.await(agents.EventUserTold, func(e *state.Event) bool { return strings.Contains(string(e.Payload), "one more thing") })
}
