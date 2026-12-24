package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// recoveryLimit is how many times in a row an agent whose harness died is
// resumed before slop-bot gives up on it (its machine's
// Policy.Recoveries): enough for a crash or two, not for a harness that
// dies on every start.
const recoveryLimit = 3

// What a resumed agent is told, by why it was resumed.
const (
	restartedNote = "slop-bot restarted, so your last turn may have been cut short. Check where you got to, then carry on."
	recoveredNote = "Your session ended unexpectedly and slop-bot resumed it, so your last turn may have been cut short. " +
		"Check where you got to, then carry on."
)

// recovery brings an agent's conversation back: it decides whether an agent
// whose harness died is resumed or given up on (verdict), and starts the
// conversation again by id, or takes back a session that outlived the
// daemon (resumeConv). It moves none of the agent's states: what a verdict
// or a resumed conversation leads to is its caller's to do. Its one write
// to the agent's record is the recovery count, which verdict both keeps
// and decides on, so the count and the decision are one step; and a
// resume rotates the agent's token.
type recovery struct {
	agents  recoveryRecords
	tickets ticketReader
	// requiredAssignee is slop-bot's user: a conversation is started again
	// only for a ticket of theirs.
	requiredAssignee tickets.UserID
	// remoteOwner is a ticketing system whose tickets their owner can end
	// or take back while the daemon is down (RequireAssignment): a session
	// is taken back only after its ticket is read.
	remoteOwner bool
	// machine, where hosts share the tickets, is this one's: another's
	// tickets have their agents there.
	machine   ident.MachineID
	harnesses Harnesses
	// rotate issues the resumed conversation's token (handOver.rotate).
	rotate func(ctx context.Context, id ident.AgentID) (string, error)
	// workspace and worktreesOf make the resumed harness's workspace
	// (Manager.workspace, Manager.worktreesOf).
	workspace   func(args *workspaceArgs) (*harness.Workspace, *briefing.Notice, error)
	worktreesOf func(a *state.Agent) []*worktree.Worktree
	// workflow and roleBrief restore the role's briefing if the saved one is
	// missing or stale, so a resumed reviewer/lead doesn't silently become a
	// plain agent.
	workflow  func(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error)
	roleBrief func(role string, id ident.TicketID) string
	// running reports whether id runs a conversation again already.
	running func(id ident.AgentID) bool
	logger  *slog.Logger
}

// recoveryRecords is what recovery reads and counts of an agent
// (state.Agents).
type recoveryRecords interface {
	Get(ctx context.Context, id ident.AgentID) (*state.Agent, error)
}

// ticketReader reads a ticket (the ticketing system).
type ticketReader interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
}

func (m *Manager) newRecovery(agents *state.Agents) *recovery {
	owner := m.opts.User
	var machine ident.MachineID
	if m.shared() {
		machine = m.opts.Machine
	}
	var workflow func(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error)
	if m.flow != nil {
		workflow = m.flow.Of
	}
	return &recovery{requiredAssignee: owner, remoteOwner: m.opts.RequireAssignment, machine: machine,
		agents: agents, tickets: m.opts.Tickets, harnesses: m.opts.Harnesses,
		rotate:    func(ctx context.Context, id ident.AgentID) (string, error) { return m.handOver.rotate(ctx, id) },
		workspace: m.workspace, worktreesOf: m.worktreesOf,
		workflow: workflow,
		roleBrief: func(role string, id ident.TicketID) string {
			return briefing.RoleBrief(role, m.opts.CLI, string(id), m.roleInstructions(role))
		},
		running: func(id ident.AgentID) bool { a, ok := m.agentOf(id); return ok && a.status.Load().ConvUp },
		logger:  m.opts.Logger,
	}
}

// recoverKind is what a recovery decided. Each but recoverNone is an event
// the agent machine takes: End{Done} or Resume{Note, Recovery}, which the
// machine counts, and gives the agent up on past its limit.
type recoverKind int

const (
	// recoverNone: nothing to do: the agent has ended, or already runs
	// again.
	recoverNone recoverKind = iota
	// recoverEnd: its ticket finished meanwhile, so it ends done.
	recoverEnd
	// recoverResume: resume it, telling it its last turn was cut short.
	recoverResume
)

// recoverVerdict is what a recovery decided for agent.
type recoverVerdict struct {
	kind  recoverKind
	agent *state.Agent
	// why is the end's or the give-up's reason; note is what a resume tells
	// the agent.
	why, note string
}

// verdict decides the recovery of agent id, whose harness died: ended, if
// its ticket has, else resumed (the machine counts the resume, and gives
// the agent up past its limit). One whose ticket isn't the user's is
// resumed too, but stopped: its resume starts nothing (Resume.AdoptOnly).
func (v *recovery) verdict(ctx context.Context, id ident.AgentID) *recoverVerdict {
	a, err := v.agents.Get(ctx, id)
	if err != nil || a.EndedAt != nil {
		return &recoverVerdict{kind: recoverNone}
	}
	// A recovery that waited for another start (recoverAfter) can find that
	// start already runs the agent again: a second harness on the same
	// conversation would be a second agent.
	if v.running(id) {
		return &recoverVerdict{kind: recoverNone, agent: a}
	}
	t, err := v.tickets.Get(ctx, a.Ticket)
	if err == nil && t.Status.Terminal() {
		return &recoverVerdict{kind: recoverEnd, agent: a, why: endReason(t.Status)}
	}
	return &recoverVerdict{kind: recoverResume, agent: a, note: recoveredNote}
}

// resumeConv brings a's conversation back: a session that outlived the
// daemon is taken back as it runs (adopted), anything else is resumed by
// id. A session that is there but can't be adopted is an error: a resume
// would start a second one under the same name. With adoptOnly nothing is
// started: no session to take back is no conversation, and no error.
func (v *recovery) resumeConv(ctx context.Context, a *state.Agent, adoptOnly bool) (s *started, adopted bool, err error) {
	s, adopted, err = v.adoptSession(ctx, a)
	if err != nil || adopted || adoptOnly {
		return s, adopted, err
	}
	s, err = v.start(ctx, a)
	return s, false, err
}

// adoptSession takes a's session back, if its harness's sessions outlive the
// daemon and a's did: the conversation runs on as it was, and keeps its
// token (the session's environment has it), where a resume starts the
// conversation again. ok is false when there is nothing to adopt.
func (v *recovery) adoptSession(ctx context.Context, a *state.Agent) (s *started, ok bool, err error) {
	h, found := v.harnesses.Harness(a.Harness)
	if !found || h.Features().Adopt == nil {
		return nil, false, nil
	}
	// Taken back whoever the ticket is assigned to: one that isn't the
	// user's any more is taken back to be stopped.
	if v.remoteOwner {
		if _, err := v.resumeTicket(ctx, a, false); err != nil {
			return nil, false, err
		}
	}
	conv, err := h.Features().Adopt(ctx, a.ID, a.ConversationID)
	switch {
	case errors.Is(err, harness.ErrNoSession):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("adopting its session: %w", err)
	}
	// Still running where it started.
	return &started{conv: conv, caps: h.Capabilities(), dir: a.ConversationDir}, true, nil
}

// resumeTicket reads a's ticket for its resume, refusing one that has ended,
// is worked on another host, or, if mine, isn't the user's.
func (v *recovery) resumeTicket(ctx context.Context, a *state.Agent, mine bool) (*tickets.Ticket, error) {
	t, err := v.tickets.Get(ctx, a.Ticket)
	if err != nil {
		return nil, err
	}
	if t.Status.Terminal() || mine && v.requiredAssignee != "" && t.AssigneeID != v.requiredAssignee {
		return nil, tickets.ErrNotPermitted
	}
	if v.machine != "" {
		if err := hosts.Elsewhere(t, v.machine); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// start resumes a's conversation by id, in the directory it started in,
// with a fresh token: state.db holds only token hashes, so the old one
// can't be handed on.
func (v *recovery) start(ctx context.Context, a *state.Agent) (*started, error) {
	h, ok := v.harnesses.Harness(a.Harness)
	if !ok {
		return nil, fmt.Errorf("harness %q isn't available", a.Harness)
	}
	t, err := v.resumeTicket(ctx, a, true)
	if err != nil {
		return nil, err
	}
	token, err := v.rotate(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	role, roleBrief := "", ""
	if v.workflow != nil {
		if wf, err := v.workflow(ctx, t.ID); err == nil && wf != nil {
			if r := teamflow.RoleFor(wf); r != "" {
				role = r
				roleBrief = v.roleBrief(role, t.ID)
			}
		}
	}
	ws, notice, err := v.workspace(&workspaceArgs{
		ctx: ctx, id: a.ID, ticket: t, spec: tickets.AgentSpec{Harness: a.Harness, Model: a.Model, Effort: a.Effort},
		wts: v.worktreesOf(a), token: token, role: role, roleBrief: roleBrief, cwd: a.ConversationDir,
	})
	if err != nil {
		return nil, err
	}
	conv, err := h.Start(ctx, ws, &harness.ConversationRef{Harness: a.Harness, Driver: a.Driver, ID: a.ConversationID})
	if err != nil {
		return nil, err
	}
	return &started{conv: conv, caps: h.Capabilities(), dir: ws.Dir, notice: notice}, nil
}

// notResumed is why an agent given up on wasn't resumed (when, e.g. " after
// a restart"). A conversation its harness has no record of any more is
// said to be gone, so the user isn't left reading a protocol error for
// what resuming again can't mend; anything else is the failure itself (a
// harness that crashed on the way up).
func notResumed(when string, err error) string {
	if errors.Is(err, harness.ErrConversationGone) {
		return fmt.Sprintf("its conversation is gone, so it couldn't be resumed%s (%v)", when, err)
	}
	return fmt.Sprintf("it couldn't be resumed%s: %v", when, err)
}
