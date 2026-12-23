package server

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// service is the schema's methods, each a call on the store the policy
// admitted it to. The generated interface it implements has every method, so
// one added to the schema doesn't build until it is here.
type service struct{ s *Server }

func answer[T any](m *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(m), nil
}

func (*service) WhoAmI(ctx context.Context, _ *connect.Request[pb.WhoAmIRequest]) (*connect.Response[pb.WhoAmIResponse], error) {
	t := callerOf(ctx).token
	return answer(&pb.WhoAmIResponse{User: string(t.User), Machine: string(t.Machine)}, nil)
}

func (*service) GetTicket(ctx context.Context, r *connect.Request[pb.GetTicketRequest]) (*connect.Response[pb.GetTicketResponse], error) {
	t, err := callerOf(ctx).store.Get(ctx, ident.TicketID(r.Msg.Id))
	if err != nil {
		return nil, err
	}
	return answer(&pb.GetTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) ListTickets(ctx context.Context, r *connect.Request[pb.ListTicketsRequest]) (*connect.Response[pb.ListTicketsResponse], error) {
	q := api.DecodeQuery(r.Msg)
	if q.Limit == 0 || q.Limit > api.MaxPage {
		q.Limit = api.MaxPage
	}
	page, err := callerOf(ctx).store.List(ctx, q)
	if err != nil {
		return nil, err
	}
	return answer(&pb.ListTicketsResponse{Tickets: api.EncodeTickets(page.Tickets), Next: string(page.Next)}, nil)
}

func (*service) CountOutstandingAgentCreated(ctx context.Context, _ *connect.Request[pb.CountOutstandingAgentCreatedRequest]) (*connect.Response[pb.CountOutstandingAgentCreatedResponse], error) {
	n, err := callerOf(ctx).store.CountOutstandingAgentCreated(ctx)
	return answer(&pb.CountOutstandingAgentCreatedResponse{Count: int64(n)}, err)
}

func (*service) GetBlockers(ctx context.Context, r *connect.Request[pb.GetBlockersRequest]) (*connect.Response[pb.GetBlockersResponse], error) {
	set, err := callerOf(ctx).store.Blockers(ctx, ident.TicketID(r.Msg.Ticket))
	if err != nil {
		return nil, err
	}
	return answer(&pb.GetBlockersResponse{BlockedBy: api.EncodeEdges(set.BlockedBy), Blocks: api.EncodeEdges(set.Blocks)}, nil)
}

func (*service) ListRecentlyDone(ctx context.Context, r *connect.Request[pb.ListRecentlyDoneRequest]) (*connect.Response[pb.ListRecentlyDoneResponse], error) {
	done, err := callerOf(ctx).store.RecentlyDone(ctx, int(min(max(r.Msg.Limit, 0), api.MaxPage)))
	return answer(&pb.ListRecentlyDoneResponse{Tickets: api.EncodeTickets(done)}, err)
}

func (*service) CreateTicket(ctx context.Context, r *connect.Request[pb.CreateTicketRequest]) (*connect.Response[pb.CreateTicketResponse], error) {
	c := callerOf(ctx)
	t, err := c.store.Create(ctx, c.by, api.DecodeNew(r.Msg))
	if err != nil {
		return nil, err
	}
	return answer(&pb.CreateTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) UpdateTicket(ctx context.Context, r *connect.Request[pb.UpdateTicketRequest]) (*connect.Response[pb.UpdateTicketResponse], error) {
	c := callerOf(ctx)
	t, err := c.store.Update(ctx, c.by, ident.TicketID(r.Msg.Id), api.DecodeChange(r.Msg))
	if err != nil {
		return nil, err
	}
	return answer(&pb.UpdateTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) AssignTicket(ctx context.Context, r *connect.Request[pb.AssignTicketRequest]) (*connect.Response[pb.AssignTicketResponse], error) {
	c := callerOf(ctx)
	t, err := c.store.AssignVersion(ctx, c.by, ident.TicketID(r.Msg.Id), tickets.UserID(r.Msg.Assignee), r.Msg.IfVersion)
	if err != nil {
		return nil, err
	}
	return answer(&pb.AssignTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) CommentOnTicket(ctx context.Context, r *connect.Request[pb.CommentOnTicketRequest]) (*connect.Response[pb.CommentOnTicketResponse], error) {
	c := callerOf(ctx)
	comment, err := c.store.Comment(ctx, c.by, ident.TicketID(r.Msg.Id), r.Msg.Body)
	if err != nil {
		return nil, err
	}
	return answer(&pb.CommentOnTicketResponse{Comment: api.EncodeComment(comment)}, nil)
}

func (*service) AddBlocker(ctx context.Context, r *connect.Request[pb.AddBlockerRequest]) (*connect.Response[pb.AddBlockerResponse], error) {
	c := callerOf(ctx)
	change, err := c.store.AddBlocker(ctx, c.by, ident.TicketID(r.Msg.Ticket), ident.TicketID(r.Msg.Blocker))
	if err != nil {
		return nil, err
	}
	return answer(&pb.AddBlockerResponse{Ticket: api.EncodeTicket(change.Ticket), Changed: change.Changed}, nil)
}

func (*service) RemoveBlocker(ctx context.Context, r *connect.Request[pb.RemoveBlockerRequest]) (*connect.Response[pb.RemoveBlockerResponse], error) {
	c := callerOf(ctx)
	change, err := c.store.RemoveBlocker(ctx, c.by, ident.TicketID(r.Msg.Ticket), ident.TicketID(r.Msg.Blocker))
	if err != nil {
		return nil, err
	}
	return answer(&pb.RemoveBlockerResponse{Ticket: api.EncodeTicket(change.Ticket), Changed: change.Changed}, nil)
}

func (*service) GetWorkflow(ctx context.Context, r *connect.Request[pb.GetWorkflowRequest]) (*connect.Response[pb.GetWorkflowResponse], error) {
	w, err := callerOf(ctx).store.GetWorkflow(ctx, ident.TicketID(r.Msg.Ticket))
	if err != nil {
		return nil, err
	}
	return answer(&pb.GetWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil)
}

func (*service) EnsureWorkflow(ctx context.Context, r *connect.Request[pb.EnsureWorkflowRequest]) (*connect.Response[pb.EnsureWorkflowResponse], error) {
	c := callerOf(ctx)
	w, err := c.store.EnsureWorkflow(ctx, c.by, api.DecodeWorkflow(r.Msg.Workflow))
	if err != nil {
		return nil, err
	}
	return answer(&pb.EnsureWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil)
}

func (*service) ImportWorkflow(ctx context.Context, r *connect.Request[pb.ImportWorkflowRequest]) (*connect.Response[pb.ImportWorkflowResponse], error) {
	c := callerOf(ctx)
	w, err := c.store.ImportWorkflow(ctx, c.by, api.DecodeWorkflow(r.Msg.Workflow))
	if err != nil {
		return nil, err
	}
	return answer(&pb.ImportWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil)
}

func (*service) ChangeWorkflow(ctx context.Context, r *connect.Request[pb.ChangeWorkflowRequest]) (*connect.Response[pb.ChangeWorkflowResponse], error) {
	c := callerOf(ctx)
	res, err := c.store.ChangeWorkflow(ctx, c.by, ident.TicketID(r.Msg.Ticket), api.DecodeWorkflowChange(r.Msg.Change))
	if err != nil {
		return nil, err
	}
	return answer(&pb.ChangeWorkflowResponse{Result: api.EncodeWorkflowResult(res)}, nil)
}

func (*service) ClaimTicket(ctx context.Context, r *connect.Request[pb.ClaimTicketRequest]) (*connect.Response[pb.ClaimTicketResponse], error) {
	c := callerOf(ctx)
	t, err := c.store.Claim(ctx, c.by, ident.TicketID(r.Msg.Id), &tickets.Machine{ID: ident.MachineID(r.Msg.Machine), Provides: r.Msg.Provides})
	if err != nil {
		return nil, err
	}
	return answer(&pb.ClaimTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) ReleaseTicket(ctx context.Context, r *connect.Request[pb.ReleaseTicketRequest]) (*connect.Response[pb.ReleaseTicketResponse], error) {
	c := callerOf(ctx)
	t, err := c.store.Release(ctx, c.by, ident.TicketID(r.Msg.Id), ident.MachineID(r.Msg.Machine))
	if err != nil {
		return nil, err
	}
	return answer(&pb.ReleaseTicketResponse{Ticket: api.EncodeTicket(t)}, nil)
}

func (*service) AckEvents(ctx context.Context, r *connect.Request[pb.AckEventsRequest]) (*connect.Response[pb.AckEventsResponse], error) {
	return answer(&pb.AckEventsResponse{}, callerOf(ctx).store.Handled(ctx, tickets.Cursor(r.Msg.UpTo)))
}

// FollowEvents sends the feed until the caller goes, its token is revoked
// or the server stops. Its token is looked at again before each batch.
func (v *service) FollowEvents(ctx context.Context, r *connect.Request[pb.FollowEventsRequest], out *connect.ServerStream[pb.FollowEventsResponse]) error {
	if in := api.UnknownField(r.Msg); in != "" {
		return unknownField(in)
	}
	c := callerOf(ctx)
	feed, err := c.store.Follow(ctx, tickets.Cursor(r.Msg.After), tickets.Cursor(r.Msg.Handled))
	if err != nil {
		return err
	}
	send := func(m *pb.FollowEventsResponse) error {
		extend(ctx)
		return out.Send(m)
	}
	beat := &pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Heartbeat{Heartbeat: &pb.Heartbeat{EverySeconds: int32(heartbeat.Seconds())}}}
	if err := send(beat); err != nil {
		return err
	}
	for v.s.stopping.Err() == nil {
		if _, err := v.s.token(ctx, c.hash); err != nil {
			return err
		}
		batch, wake, err := feed.Next(ctx)
		if err != nil {
			return err
		}
		for i := range batch {
			if err := send(&pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Event{Event: api.EncodeEvent(&batch[i])}}); err != nil {
				return err
			}
		}
		if len(batch) > 0 {
			continue
		}
		select {
		case <-wake:
		case <-v.s.clock.After(heartbeat):
			if err := send(beat); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-v.s.stopping.Done():
		}
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("the server is stopping"))
}
