package reads

import (
	"context"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (s *Service) ListTickets(ctx context.Context, r *connect.Request[pb.ListTicketsRequest]) (*connect.Response[pb.ListTicketsResponse], error) {
	q := &tickets.Query{After: tickets.PageToken(r.Msg.PageToken), Limit: pageSize(r.Msg.PageSize)}
	for _, v := range r.Msg.Statuses {
		status := tickets.Status(v)
		if !status.Valid() {
			return nil, rpcError(tickets.ErrInvalid)
		}
		q.Statuses = append(q.Statuses, status)
	}
	page, err := s.Tickets.List(ctx, q)
	if err != nil {
		return nil, rpcError(err)
	}
	return connect.NewResponse(&pb.ListTicketsResponse{
		Tickets: s.summaries(ctx, page.Tickets), NextPageToken: string(page.Next),
	}), nil
}

func (s *Service) summaries(ctx context.Context, ts []*tickets.Ticket) []*pb.Ticket {
	views := s.Summaries(ctx, ts)
	out := make([]*pb.Ticket, len(views))
	for i := range views {
		out[i] = summary(&views[i])
	}
	return out
}

func (s *Service) GetTicket(ctx context.Context, r *connect.Request[pb.GetTicketRequest]) (*connect.Response[pb.GetTicketResponse], error) {
	seq, err := s.Events.Latest(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	t, err := s.Detail(ctx, ident.TicketID(r.Msg.Id))
	if err != nil {
		return nil, rpcError(err)
	}
	out := detail(t)
	from := tickets.Status(t.Status)
	for _, to := range []tickets.Status{tickets.StatusPreparing, tickets.StatusOpen, tickets.StatusCancelled} {
		if from != tickets.StatusDiscussion && from != to && tickets.CanTransition(from, to) {
			out.Transitions = append(out.Transitions, string(to))
		}
	}
	out.Cursor = seq
	runs, err := s.Agents.ForTicket(ctx, ident.TicketID(t.ID))
	if err != nil {
		return nil, rpcError(err)
	}
	for _, r := range runs {
		run := &pb.Run{
			Agent: string(r.ID),
			Spec:  spec(api.AgentSpec{Harness: r.Harness, Model: r.Model, Effort: r.Effort}),
			State: string(r.State), Started: stamp(r.CreatedAt), Ended: optional(r.EndedAt),
			MovedTo: display(r.MovedTo.Harness),
		}
		for _, w := range r.Worktrees {
			run.Worktrees = append(run.Worktrees, &pb.Worktree{Repo: display(w.Repo), Branch: display(w.Branch), Primary: w.Primary})
		}
		out.Runs = append(out.Runs, run)
	}
	st, err := s.Status(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	for i := range st.Agents {
		a := &st.Agents[i]
		if a.Ticket != t.ID {
			continue
		}
		out.Agents = append(out.Agents, agent(a, s.Now()))
		asks, err := s.Messages.OpenAsksFrom(ctx, ident.AgentID(a.ID))
		if err != nil {
			return nil, rpcError(err)
		}
		for _, ask := range asks {
			out.Questions = append(out.Questions, question(ask))
		}
	}
	return connect.NewResponse(out), nil
}

func spec(a api.AgentSpec) *pb.Spec {
	return &pb.Spec{Harness: display(a.Harness), Model: display(a.Model), Effort: display(a.Effort)}
}

func ref(t api.TicketRef) *pb.TicketRef {
	return &pb.TicketRef{Id: t.ID, Title: display(t.Title), Status: t.Status}
}

func summary(t *api.Ticket) *pb.Ticket {
	out := &pb.Ticket{
		Version: t.Version, Discussion: display(t.Discussion),
		Id: t.ID, Title: display(t.Title), Status: t.Status, Assignee: display(t.Assignee),
		Repos: labels(t.Repos), Spec: spec(t.Agent), InvalidSpec: t.SpecError != "",
		AutoMerge: t.AutoMerge, Urgent: t.Urgent, UrgentReason: display(t.UrgentReason),
		Background: t.Background, Parent: t.Parent, CreatedAt: stamp(t.CreatedAt),
		UpdatedAt: stamp(t.UpdatedAt), Needs: t.Needs, UnmetNeeds: t.UnmetNeeds, WorkedOn: display(t.WorkedOn),
		PutOff: t.PutOff, PutOffReason: display(t.PutOffReason),
	}
	if s := t.Share; s != nil {
		out.Share = &pb.Share{Project: s.Project, Issue: int64(s.Issue), Url: s.URL, Elsewhere: s.Elsewhere, Behind: s.Problem != ""}
	}
	for _, b := range t.BlockedBy {
		out.BlockedBy = append(out.BlockedBy, ref(b))
	}
	for _, r := range t.Reviews {
		out.Reviews = append(out.Reviews, &pb.Review{
			Repo: display(r.Repo), Url: reviewURL(r.URL), Number: int64(r.Number), State: r.State,
			Branch: display(r.Branch), CheckedAt: stamp(r.CheckedAt),
		})
	}
	return out
}

func detail(t *api.Ticket) *pb.GetTicketResponse {
	out := &pb.GetTicketResponse{Ticket: summary(t), Body: display(t.Body), Debt: debts(t.Debt)}
	for _, c := range t.Comments {
		author := c.Author.Kind
		if c.Author.Agent != "" {
			author = c.Author.Agent
		}
		out.Comments = append(out.Comments, &pb.Comment{Id: c.ID, Author: author, Body: display(c.Body), CreatedAt: stamp(c.CreatedAt)})
	}
	for _, e := range t.Blockers.BlockedBy {
		out.AllBlockers = append(out.AllBlockers, ref(e.Ticket))
	}
	for _, e := range t.Blockers.Blocks {
		out.Blocks = append(out.Blocks, ref(e.Ticket))
	}
	return out
}

func debts(ds []api.Debt) []*pb.Debt {
	out := make([]*pb.Debt, len(ds))
	for i, d := range ds {
		out[i] = &pb.Debt{
			Id: d.ID, Repo: display(d.Repo), Path: display(d.Path), Line: int64(d.Line),
			Kind: display(d.Kind), Body: display(d.Body), RecordedBy: d.RecordedBy,
			CreatedAt: stamp(d.CreatedAt), Paydown: d.Paydown, Open: d.Open,
			ClosedAt: optional(d.ClosedAt), ClosedBy: d.ClosedBy, CloseReason: display(d.CloseReason),
		}
	}
	return out
}
