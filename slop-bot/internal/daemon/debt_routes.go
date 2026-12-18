package daemon

import (
	"context"
	"fmt"
	"strconv"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/debt"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// debtLog is what the routes use of debt.Service.
type debtLog interface {
	Add(ctx context.Context, by ident.Principal, n *debt.NewItem) (*state.Debt, bool, error)
	Get(ctx context.Context, id int64) (*state.Debt, error)
	List(ctx context.Context, q *state.DebtQuery) ([]state.Debt, error)
	Close(ctx context.Context, id int64, reason string, ticket ident.TicketID) (*state.Debt, error)
}

// debtRoutes is the tech-debt log's API: a thin layer over its service.
type debtRoutes struct{ log debtLog }

func (dr *debtRoutes) register(s *control.Server) {
	control.Handle(s, api.DebtAddRoute, dr.add)
	control.Handle(s, api.DebtListRoute, dr.list)
	control.Handle(s, api.DebtGetRoute, dr.get)
	control.Handle(s, api.DebtCloseRoute, dr.close)
}

func (dr *debtRoutes) add(r *control.Request, in *api.NewDebt) (*api.DebtAdded, error) {
	d, added, err := dr.log.Add(r.Context(), r.By, &debt.NewItem{Repo: in.Repo, Where: in.Where, Kind: in.Kind, Body: in.Body})
	if err != nil {
		return nil, err
	}
	return &api.DebtAdded{Debt: apiDebt(d), Duplicate: !added}, nil
}

func (dr *debtRoutes) list(r *control.Request, _ *api.None) (*[]api.Debt, error) {
	q := r.URL.Query()
	ds, err := dr.log.List(r.Context(), &state.DebtQuery{Repo: q.Get("repo"), All: q.Has("all")})
	if err != nil {
		return nil, err
	}
	out := apiDebts(ds)
	return &out, nil
}

func (dr *debtRoutes) get(r *control.Request, _ *api.None) (*api.Debt, error) {
	id, err := debtID(r)
	if err != nil {
		return nil, err
	}
	d, err := dr.log.Get(r.Context(), id)
	if err != nil {
		return nil, err
	}
	out := apiDebt(d)
	return &out, nil
}

func (dr *debtRoutes) close(r *control.Request, in *api.CloseDebt) (*api.Debt, error) {
	id, err := debtID(r)
	if err != nil {
		return nil, err
	}
	d, err := dr.log.Close(r.Context(), id, in.Reason, ident.TicketID(in.Ticket))
	if err != nil {
		return nil, err
	}
	out := apiDebt(d)
	return &out, nil
}

func debtID(r *control.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: %q isn't a debt item id", debt.ErrInvalid, r.PathValue("id"))
	}
	return id, nil
}

func apiDebt(d *state.Debt) api.Debt {
	return api.Debt{
		ID: d.ID, Repo: d.Repo, Path: d.Path, Line: d.Line, Kind: d.Kind, Body: d.Body, RecordedBy: string(d.RecordedBy),
		CreatedAt: d.CreatedAt, Paydown: string(d.Paydown), Open: d.Open(), ClosedAt: d.ClosedAt,
		CloseReason: d.CloseReason, ClosedBy: string(d.ClosedBy),
	}
}

func apiDebts(ds []state.Debt) []api.Debt {
	out := make([]api.Debt, 0, len(ds))
	for i := range ds {
		out = append(out, apiDebt(&ds[i]))
	}
	return out
}

// Checking a fix needs no separate round trip for the ticket's blocker graph.
type ticketStatus struct{ system tickets.TicketingSystem }

func (t ticketStatus) Status(ctx context.Context, id ident.TicketID) (tickets.Status, error) {
	tk, err := t.system.Get(ctx, id)
	if err != nil {
		return "", err
	}
	return tk.Status, nil
}
