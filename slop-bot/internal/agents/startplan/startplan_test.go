package startplan_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/startplan"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// workflow answers what a test gives it.
type workflow struct {
	has, blocked, needsReviewer bool
	pool                        state.Pool // none when blank
}

func (w *workflow) Has(*tickets.Ticket) bool                 { return w.has }
func (w *workflow) Pool(*tickets.Ticket) (state.Pool, bool)  { return w.pool, w.pool != "" }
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
		var want []*tickets.Ticket
		if tc.want {
			want = []*tickets.Ticket{tc.t}
		}
		plan := rules().Plan([]*tickets.Ticket{tc.t}, movedIDs(tc.moved, "1"), nil)
		assert.Equal(t, want, plan.LetGo, name)
	}
}

// The start in flight has the ticket: letting its claim go would give another
// host the same work.
func TestAClaimWithAStartInFlightIsKeptAndNotStartedAgain(t *testing.T) {
	t.Parallel()
	tk := ticket(tickets.StatusOpen, claimed("here"), needs("gpu"))
	assert.Equal(t, &startplan.Plan{}, rules().Plan([]*tickets.Ticket{tk}, nil, map[ident.TicketID]bool{"1": true}))
}

// Tickets that need something this host has go first, oldest first within
// each, and background ones apart from the rest whatever they need.
func TestAPassOffersTicketsWithNeedsFirstAndBackgroundOnesApart(t *testing.T) {
	t.Parallel()
	mk := func(id ident.TicketID, background bool, needs ...string) *tickets.Ticket {
		return &tickets.Ticket{ID: id, Status: tickets.StatusOpen, Background: background, Needs: needs}
	}
	plan := rules().Plan([]*tickets.Ticket{
		mk("bg", true), mk("bg blender", true, "blender"), mk("plain", false), mk("blender", false, "blender"),
		mk("gpu", false, "gpu"), mk("plain 2", false), mk("blender 2", false, "blender"), mk("bg 2", true),
	}, nil, nil)
	assert.Equal(t, []ident.TicketID{"blender", "blender 2", "plain", "plain 2"}, offered(plan.Normal))
	assert.Equal(t, []ident.TicketID{"bg blender", "bg", "bg 2"}, offered(plan.Background))
	assert.Empty(t, plan.LetGo)
}

func TestACordonedHostIsOfferedOnlyMovedTickets(t *testing.T) {
	t.Parallel()
	ts := []*tickets.Ticket{
		{ID: "new", Status: tickets.StatusOpen}, {ID: "moved", Status: tickets.StatusInProgress},
		{ID: "new bg", Status: tickets.StatusOpen, Background: true}, {ID: "moved bg", Status: tickets.StatusInProgress, Background: true},
	}
	r := rules()
	r.Cordoned = true
	plan := r.Plan(ts, movedIDs(true, "moved", "moved bg"), nil)
	assert.Equal(t, []startplan.Offer{{Ticket: ts[1], Moved: true}}, plan.Normal)
	assert.Equal(t, []startplan.Offer{{Ticket: ts[3], Moved: true}}, plan.Background)

	r.Cordoned = false
	plan = r.Plan(ts, nil, nil)
	assert.Equal(t, []startplan.Offer{{Ticket: ts[0]}}, plan.Normal, "one under way that wasn't moved is its agent's")
	assert.Equal(t, []startplan.Offer{{Ticket: ts[2]}}, plan.Background)
}

func movedIDs(moved bool, ids ...ident.TicketID) map[ident.TicketID]bool {
	out := map[ident.TicketID]bool{}
	for _, id := range ids {
		out[id] = moved
	}
	return out
}

func offered(offers []startplan.Offer) (ids []ident.TicketID) {
	for _, o := range offers {
		ids = append(ids, o.Ticket.ID)
	}
	return ids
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
