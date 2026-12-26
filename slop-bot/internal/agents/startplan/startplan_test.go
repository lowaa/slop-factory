package startplan_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/startplan"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// workflow answers what a test gives it.
type workflow struct{ has, blocked, needsReviewer bool }

func (w *workflow) Has(*tickets.Ticket) bool                 { return w.has }
func (w *workflow) Blocked(*tickets.Ticket) bool             { return w.blocked }
func (w *workflow) NeedsReviewer(*tickets.Ticket, bool) bool { return w.needsReviewer }

// rules are a host called here that provides blender, outside the workflow.
func rules() *startplan.Rules {
	return &startplan.Rules{
		Machine:  "here",
		Config:   &config.Config{Host: config.Host{Provides: []string{"blender"}}},
		Loaded:   func(string) bool { return true },
		Workflow: &workflow{},
	}
}

func ticket(status tickets.Status, mut ...func(*tickets.Ticket)) *tickets.Ticket {
	t := &tickets.Ticket{ID: "1", Status: status}
	for _, f := range mut {
		f(t)
	}
	return t
}

func claimed(by ident.MachineID) func(*tickets.Ticket) {
	return func(t *tickets.Ticket) { t.ClaimedBy = by }
}

func needs(labels ...string) func(*tickets.Ticket) {
	return func(t *tickets.Ticket) { t.Needs = labels }
}

func blocked(t *tickets.Ticket) { t.BlockedBy = []tickets.TicketRef{{ID: "2"}} }

func TestWhatIsWorkForAnAgentHere(t *testing.T) {
	t.Parallel()
	const (
		preparing, open        = tickets.StatusPreparing, tickets.StatusOpen
		inProgress, discussion = tickets.StatusInProgress, tickets.StatusDiscussion
	)
	for name, tc := range map[string]struct {
		t           *tickets.Ticket
		want, moved bool // moved: whether it is once the ticket was moved
	}{
		"preparing":                    {ticket(preparing), true, true},
		"open":                         {ticket(open), true, true},
		"blocked while preparing":      {ticket(preparing, blocked), true, true},
		"open and blocked":             {ticket(open, blocked), false, false},
		"in progress":                  {ticket(inProgress), false, true},
		"in discussion":                {ticket(discussion), false, true},
		"in progress and blocked":      {ticket(inProgress, blocked), false, true},
		"in discussion and blocked":    {ticket(discussion, blocked), false, true},
		"done":                         {ticket(tickets.StatusDone), false, false},
		"cancelled":                    {ticket(tickets.StatusCancelled), false, false},
		"misconfigured":                {ticket(tickets.StatusMisconfigured), false, false},
		"claimed here":                 {ticket(open, claimed("here")), true, true},
		"claimed elsewhere":            {ticket(open, claimed("there")), false, false},
		"needing what is here":         {ticket(open, needs("blender")), true, true},
		"needing what isn't":           {ticket(open, needs("gpu")), false, true},
		"needing one of each":          {ticket(open, needs("blender", "gpu")), false, true},
		"elsewhere, needing what isnt": {ticket(open, claimed("there"), needs("gpu")), false, false},
	} {
		assert.Equal(t, tc.want, rules().Workable(tc.t, false), name)
		assert.Equal(t, tc.moved, rules().Workable(tc.t, true), "%s, moved", name)
	}
}

func TestTheWorkflowRefusesAStartAndAsksForAReviewer(t *testing.T) {
	t.Parallel()
	r := rules()
	r.Workflow = &workflow{needsReviewer: true}
	assert.True(t, r.Workable(ticket(tickets.StatusInProgress), false), "a review under way that has no reviewer")
	r.Workflow = &workflow{blocked: true}
	assert.False(t, r.Workable(ticket(tickets.StatusPreparing), false))
	r.Workflow = &workflow{blocked: true, needsReviewer: true}
	assert.False(t, r.Workable(ticket(tickets.StatusInProgress), false), "a start its blockers would refuse")
}

func TestAClaimIsStrandedOnlyWhereTheTicketWaitsAndCantStart(t *testing.T) {
	t.Parallel()
	gpu := needs("gpu")
	for name, tc := range map[string]struct {
		t           *tickets.Ticket
		moved, want bool
	}{
		"preparing":            {t: ticket(tickets.StatusPreparing, claimed("here"), gpu), want: true},
		"open":                 {t: ticket(tickets.StatusOpen, claimed("here"), gpu), want: true},
		"moved":                {t: ticket(tickets.StatusOpen, claimed("here"), gpu), moved: true},
		"under way":            {t: ticket(tickets.StatusInProgress, claimed("here"), gpu)},
		"another host's claim": {t: ticket(tickets.StatusOpen, claimed("there"), gpu)},
		"no claim":             {t: ticket(tickets.StatusOpen, gpu)},
		"startable":            {t: ticket(tickets.StatusOpen, claimed("here"), needs("blender"))},
	} {
		assert.Equal(t, tc.want, rules().Stranded(tc.t, tc.moved), name)
	}
}

// Sharing its tickets, a host also needs the ticket's harness, loaded.
func TestAHarnessThatIsntLoadedStartsNothing(t *testing.T) {
	t.Parallel()
	r := rules()
	r.Config.Ticketing.System = config.TicketingSlopTickets
	r.Config.Harnesses = map[string]*config.HarnessConfig{"pi": {}}
	tk := ticket(tickets.StatusOpen)
	tk.Agent.Harness = "pi"
	assert.True(t, r.Workable(tk, false))
	r.Loaded = func(name string) bool { return name != "pi" }
	assert.False(t, r.Workable(tk, false))
}

// Asking is a query, so only tickets it decides something for are asked about.
func TestOnlyTicketsAMoveMattersForAreAskedAbout(t *testing.T) {
	t.Parallel()
	ids := func(ids ...ident.TicketID) []ident.TicketID { return ids }
	ts := []*tickets.Ticket{
		{ID: "preparing", Status: tickets.StatusPreparing},
		{ID: "open", Status: tickets.StatusOpen},
		{ID: "in progress", Status: tickets.StatusInProgress},
		{ID: "discussion", Status: tickets.StatusDiscussion},
		{ID: "stranded", Status: tickets.StatusPreparing, ClaimedBy: "here", Needs: []string{"gpu"}},
	}
	r := rules()
	assert.Equal(t, ids("in progress", "discussion", "stranded"), r.AskMoved(ts))
	r.Workflow = &workflow{has: true}
	assert.Equal(t, ids("open", "in progress", "discussion", "stranded"), r.AskMoved(ts), "and open ones in the workflow")
	r = rules()
	r.Cordoned = true
	assert.Equal(t, ids("preparing", "open", "in progress", "discussion", "stranded"), r.AskMoved(ts), "it decides everything on a cordoned host")
}
