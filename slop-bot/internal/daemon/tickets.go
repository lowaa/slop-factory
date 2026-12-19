package daemon

import (
	"context"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ticketService is what the ticket routes use of ticketsvc.Service, which
// owns slop-bot's rules over the ticketing system's.
type ticketService interface {
	Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket, filing *ticketsvc.Filing) (*tickets.Ticket, error)
	List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error)
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, *tickets.BlockerSet, error)
	Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange, spec *ticketsvc.SpecChange) (*tickets.Ticket, error)
	Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee string) (*tickets.Ticket, error)
	Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error)
	AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error)
	RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error)
	User(id string) tickets.UserID
}

// reviewRefresher looks a ticket's reviews up now (reviews.Service).
type reviewRefresher interface {
	Refresh(ctx context.Context, ticket ident.TicketID) []state.Review
}

// mover moves a started ticket to another harness (agents.Manager).
type mover interface {
	Move(ctx context.Context, p ident.Principal, req *agents.MoveRequest) (*agents.Moved, error)
}

// harnessHistory is the agents a ticket has had (state.Agents).
type harnessHistory interface {
	ForTicket(ctx context.Context, ticket ident.TicketID) ([]*state.Agent, error)
}

// debtLinks is what filing and reading a ticket use of debt.Service: the
// debt items a ticket pays down.
type debtLinks interface {
	PayDown(ctx context.Context, ids []int64, file func() (*tickets.Ticket, error)) (*tickets.Ticket, error)
	PaidDownBy(ctx context.Context, ticket ident.TicketID) ([]state.Debt, error)
}

// ticketRoutes is the ticket API: a thin layer over the service.
type ticketRoutes struct {
	svc     ticketService
	views   *views
	reviews reviewRefresher
	mover   mover
	history harnessHistory
	debt    debtLinks
	audits  interface {
		CheckPaydown(context.Context, ident.TicketID, bool) (bool, error)
	}
}

func (tr *ticketRoutes) register(s *control.Server) {
	control.Handle(s, api.CreateTicketRoute, tr.create)
	control.Handle(s, api.ListTicketsRoute, tr.list)
	control.Handle(s, api.GetTicketRoute, tr.get)
	control.Handle(s, api.UpdateTicketRoute, tr.update)
	control.Handle(s, api.AssignRoute, tr.assign)
	control.Handle(s, api.CommentRoute, tr.comment)
	control.Handle(s, api.AddBlockerRoute, tr.addBlocker)
	control.Handle(s, api.RemoveBlockerRoute, tr.removeBlocker)
	control.Handle(s, api.RefreshReviewsRoute, tr.refreshReviews)
	control.Handle(s, api.MoveTicketRoute, tr.move)
}

func ticketID(r *control.Request) ident.TicketID { return ident.TicketID(r.PathValue("id")) }

// create files the ticket; one naming debt items it pays down is filed
// through the debt log, which links them.
func (tr *ticketRoutes) create(r *control.Request, in *api.NewTicket) (*api.Ticket, error) {
	file := func() (*tickets.Ticket, error) {
		// PayDown serialises link validation, the cap check and creation.
		filing := &ticketsvc.Filing{Assign: in.Assign}
		if !r.By.IsUser() {
			var err error
			filing.AuditPaydown, err = tr.audits.CheckPaydown(r.Context(), r.By.Ticket, len(in.Debt) > 0)
			if err != nil {
				return nil, err
			}
		}
		return tr.svc.Create(r.Context(), r.By, newTicketFrom(in), filing)
	}
	var t *tickets.Ticket
	var err error
	if len(in.Debt) > 0 {
		t, err = tr.debt.PayDown(r.Context(), in.Debt, file)
	} else {
		t, err = file()
	}
	if err != nil {
		return nil, err
	}
	return tr.views.ticket(t), nil
}

func (tr *ticketRoutes) list(r *control.Request, _ *api.None) (*[]api.Ticket, error) {
	q := &tickets.Query{}
	for _, s := range r.URL.Query()["status"] {
		for _, one := range strings.Split(s, ",") {
			q.Statuses = append(q.Statuses, tickets.Status(one))
		}
	}
	if a, ok := r.URL.Query()["assignee"]; ok {
		id := tr.svc.User(a[0])
		q.Assignee = &id
	}
	ts, err := tr.svc.List(r.Context(), q)
	if err != nil {
		return nil, err
	}
	out := tr.views.tickets(ts)
	tr.views.withReviews(r.Context(), *out)
	return out, nil
}

func (tr *ticketRoutes) get(r *control.Request, _ *api.None) (*api.Ticket, error) {
	out, err := tr.detail(r.Context(), ticketID(r))
	if err != nil {
		return nil, err
	}
	if runs, err := tr.history.ForTicket(r.Context(), ident.TicketID(out.ID)); err == nil {
		out.Harnesses = apiHarnessRuns(runs)
	}
	return out, nil
}

func (tr *ticketRoutes) detail(ctx context.Context, id ident.TicketID) (*api.Ticket, error) {
	t, bs, err := tr.svc.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	out := tr.views.ticket(t)
	out.Blockers = &api.Blockers{BlockedBy: apiEdges(bs.BlockedBy), Blocks: apiEdges(bs.Blocks)}
	// Extra, as the reviews are: a read that can't have it still shows the
	// ticket.
	if ds, err := tr.debt.PaidDownBy(ctx, t.ID); err == nil && len(ds) > 0 {
		out.Debt = apiDebts(ds)
	}
	one := []api.Ticket{*out}
	tr.views.withReviews(ctx, one)
	return &one[0], nil
}

func (tr *ticketRoutes) update(r *control.Request, in *api.TicketChange) (*api.Ticket, error) {
	ch, spec := ticketChangeFrom(in)
	t, err := tr.svc.Update(r.Context(), r.By, ticketID(r), ch, spec)
	if err != nil {
		return nil, err
	}
	return tr.views.ticket(t), nil
}

func (tr *ticketRoutes) assign(r *control.Request, in *api.Assign) (*api.Ticket, error) {
	t, err := tr.svc.Assign(r.Context(), r.By, ticketID(r), in.Assignee)
	if err != nil {
		return nil, err
	}
	return tr.views.ticket(t), nil
}

func (tr *ticketRoutes) comment(r *control.Request, in *api.NewComment) (*api.Comment, error) {
	c, err := tr.svc.Comment(r.Context(), r.By, ticketID(r), in.Body)
	if err != nil {
		return nil, err
	}
	return apiComment(c), nil
}

func (tr *ticketRoutes) addBlocker(r *control.Request, in *api.NewBlocker) (*api.BlockerChange, error) {
	return tr.blockerChange(tr.svc.AddBlocker(r.Context(), r.By, ticketID(r), ident.TicketID(in.On)))
}

func (tr *ticketRoutes) removeBlocker(r *control.Request, _ *api.None) (*api.BlockerChange, error) {
	return tr.blockerChange(tr.svc.RemoveBlocker(r.Context(), r.By, ticketID(r), ident.TicketID(r.PathValue("blocker"))))
}

func (tr *ticketRoutes) blockerChange(ch *tickets.BlockerChange, err error) (*api.BlockerChange, error) {
	if err != nil {
		return nil, err
	}
	return &api.BlockerChange{Ticket: *tr.views.ticket(ch.Ticket), Changed: ch.Changed}, nil
}

func (tr *ticketRoutes) refreshReviews(r *control.Request, _ *api.None) (*[]api.Review, error) {
	id := ticketID(r)
	if _, _, err := tr.svc.Get(r.Context(), id); err != nil {
		return nil, err
	}
	out := apiReviews(tr.reviews.Refresh(r.Context(), id))
	if out == nil {
		out = []api.Review{}
	}
	return &out, nil
}

func (tr *ticketRoutes) move(r *control.Request, in *api.AgentSpec) (*api.MovedTicket, error) {
	m, err := tr.mover.Move(r.Context(), r.By, &agents.MoveRequest{
		Ticket: ticketID(r), Spec: tickets.AgentSpec{Harness: in.Harness, Model: in.Model, Effort: in.Effort}, Why: "moved by the user",
	})
	if err != nil {
		return nil, err
	}
	return &api.MovedTicket{Agent: string(m.Agent), From: m.From, To: apiSpec(m.To)}, nil
}
