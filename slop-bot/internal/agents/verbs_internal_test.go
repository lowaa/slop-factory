package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// These test the agent verbs at their own seam: what each declares for the
// calling agent, which is all of the agent's state a verb touches. The asks
// are a real state.db; the ticket is a fake that returns what it's given
// and records the changes asked of it.

type verbTicket struct {
	t        tickets.Ticket
	changes  []*tickets.TicketChange
	comments []string
}

func (v *verbTicket) Get(context.Context, ident.TicketID) (*tickets.Ticket, error) {
	t := v.t
	return &t, nil
}

func (v *verbTicket) Update(_ context.Context, _ ident.Principal, _ ident.TicketID, c *tickets.TicketChange) (*tickets.Ticket, error) {
	v.changes = append(v.changes, c)
	return &v.t, nil
}

func (v *verbTicket) Comment(_ context.Context, _ ident.Principal, _ ident.TicketID, body string) (*tickets.Comment, error) {
	v.comments = append(v.comments, body)
	return &tickets.Comment{Body: body}, nil
}

var declNames = map[agentfsm.Declared]string{
	agentfsm.DeclAsk: "ask", agentfsm.DeclMerge: "ready_to_merge", agentfsm.DeclDone: "done", agentfsm.DeclNone: "none",
}

type declaring struct {
	v        *agentVerbs
	r        *agent
	tk       *verbTicket
	declared []string
	p        ident.Principal
}

func newDeclaring(t *testing.T, status tickets.Status) *declaring {
	t.Helper()
	r := storedAgent(t)
	x := &declaring{v: r.mgr().verbs, r: r, tk: &verbTicket{t: tickets.Ticket{ID: "1", Status: status}},
		p: ident.AgentPrincipal(r.id, r.ticket)}
	x.v.tickets = x.tk
	x.v.own = func(ident.Principal) (*agent, error) { return r, nil }
	x.v.declare = func(_ context.Context, _ *agent, d agentfsm.Declared, summary string) error {
		x.declared = append(x.declared, declNames[d]+":"+summary)
		return nil
	}
	x.v.startDiscussion = func(context.Context, ident.Principal, ident.TicketID, string) error { return nil }
	x.v.tellUserOnce = func(context.Context, ident.AgentID, string) {}
	x.v.event = func(context.Context, string, ident.AgentID, ident.TicketID, any) {}
	return x
}

// Each verb that says what the agent does at its turn's end declares it,
// once, after its own write has gone.
func TestEachVerbDeclaresWhatTheAgentWillDo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		verb func(x *declaring) error
		want string
	}{
		{"ask", func(x *declaring) error { _, err := x.v.ask(ctx, x.p, "which way?", nil, ""); return err }, "ask:"},
		{"discuss", func(x *declaring) error { return x.v.discuss(ctx, x.p, "drop the table?", nil, "") }, "none:"},
		{"ready to merge", func(x *declaring) error { return x.v.readyToMerge(ctx, x.p, "#1") }, "ready_to_merge:"},
		{"done", func(x *declaring) error { return x.v.done(ctx, x.p, "shipped") }, "done:shipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newDeclaring(t, tickets.StatusInProgress)

			require.NoError(t, tc.verb(x))

			assert.Equal(t, []string{tc.want}, x.declared)
		})
	}
}

// A verb refused declares nothing: a done for a ticket that can't get there,
// a ready-to-merge for one that merges itself.
func TestARefusedVerbDeclaresNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	x := newDeclaring(t, tickets.StatusDiscussion)
	require.ErrorIs(t, x.v.done(ctx, x.p, "shipped"), ErrCantFinish)

	x.tk.t.Status, x.tk.t.AutoMerge = tickets.StatusInProgress, true
	require.ErrorIs(t, x.v.readyToMerge(ctx, x.p, ""), ErrHasAutoMerge)

	assert.Empty(t, x.declared)
	assert.Empty(t, x.tk.comments)
}

// A note is the agent's own record, and declares nothing.
func TestANoteDeclaresNothing(t *testing.T) {
	t.Parallel()
	x := newDeclaring(t, tickets.StatusInProgress)

	require.NoError(t, x.v.setNote(context.Background(), x.p, "halfway"))

	a, err := x.r.mgr().opts.State.Agents.Get(context.Background(), x.r.id)
	require.NoError(t, err)
	assert.Equal(t, "halfway", a.ProgressNote)
	assert.Empty(t, x.declared)
}
