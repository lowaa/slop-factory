package server

import (
	"context"

	"github.com/lowaa/go-server-kit/web/rpc"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// service is the schema's methods, each a call on the store the policy
// admitted it to. The generated interface it implements has every method, so
// one added to the schema doesn't build until it is here.
type service struct{}

func (*service) WhoAmI(ctx context.Context, _ *pb.WhoAmIRequest) (*pb.WhoAmIResponse, error) {
	c := callerOf(ctx)
	return &pb.WhoAmIResponse{User: string(c.token.User), Machine: string(c.token.Machine), StoreId: string(c.store.StoreID())}, nil
}

func (*service) GetTicket(ctx context.Context, r *pb.GetTicketRequest) (*pb.GetTicketResponse, error) {
	t, err := callerOf(ctx).store.Get(ctx, ident.TicketID(r.Id))
	if err != nil {
		return nil, err
	}
	return &pb.GetTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) ListTickets(ctx context.Context, r *pb.ListTicketsRequest) (*pb.ListTicketsResponse, error) {
	q := api.DecodeQuery(r)
	if q.Limit == 0 || q.Limit > api.MaxPage {
		q.Limit = api.MaxPage
	}
	page, err := callerOf(ctx).store.List(ctx, q)
	if err != nil {
		return nil, err
	}
	return &pb.ListTicketsResponse{Tickets: api.EncodeTickets(page.Tickets), Next: string(page.Next)}, nil
}

func (*service) CountOutstandingAgentCreated(ctx context.Context, _ *pb.CountOutstandingAgentCreatedRequest) (*pb.CountOutstandingAgentCreatedResponse, error) {
	n, err := callerOf(ctx).store.CountOutstandingAgentCreated(ctx)
	return &pb.CountOutstandingAgentCreatedResponse{Count: int64(n)}, err
}

func (*service) GetBlockers(ctx context.Context, r *pb.GetBlockersRequest) (*pb.GetBlockersResponse, error) {
	set, err := callerOf(ctx).store.Blockers(ctx, ident.TicketID(r.Ticket))
	if err != nil {
		return nil, err
	}
	return &pb.GetBlockersResponse{BlockedBy: api.EncodeEdges(set.BlockedBy), Blocks: api.EncodeEdges(set.Blocks)}, nil
}

func (*service) ListRecentlyDone(ctx context.Context, r *pb.ListRecentlyDoneRequest) (*pb.ListRecentlyDoneResponse, error) {
	done, err := callerOf(ctx).store.RecentlyDone(ctx, int(min(max(r.Limit, 0), api.MaxPage)))
	return &pb.ListRecentlyDoneResponse{Tickets: api.EncodeTickets(done)}, err
}

func (*service) CreateTicket(ctx context.Context, r *pb.CreateTicketRequest) (*pb.CreateTicketResponse, error) {
	c := callerOf(ctx)
	t, err := c.store.Create(ctx, c.by, api.DecodeNew(r))
	if err != nil {
		return nil, err
	}
	return &pb.CreateTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) UpdateTicket(ctx context.Context, r *pb.UpdateTicketRequest) (*pb.UpdateTicketResponse, error) {
	c := callerOf(ctx)
	t, err := c.store.Update(ctx, c.by, ident.TicketID(r.Id), api.DecodeChange(r))
	if err != nil {
		return nil, err
	}
	return &pb.UpdateTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) AssignTicket(ctx context.Context, r *pb.AssignTicketRequest) (*pb.AssignTicketResponse, error) {
	c := callerOf(ctx)
	t, err := c.store.AssignVersion(ctx, c.by, ident.TicketID(r.Id), tickets.UserID(r.Assignee), r.IfVersion)
	if err != nil {
		return nil, err
	}
	return &pb.AssignTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) CommentOnTicket(ctx context.Context, r *pb.CommentOnTicketRequest) (*pb.CommentOnTicketResponse, error) {
	c := callerOf(ctx)
	comment, err := c.store.Comment(ctx, c.by, ident.TicketID(r.Id), r.Body)
	if err != nil {
		return nil, err
	}
	return &pb.CommentOnTicketResponse{Comment: api.EncodeComment(comment)}, nil
}

func (*service) AddBlocker(ctx context.Context, r *pb.AddBlockerRequest) (*pb.AddBlockerResponse, error) {
	c := callerOf(ctx)
	change, err := c.store.AddBlocker(ctx, c.by, ident.TicketID(r.Ticket), ident.TicketID(r.Blocker))
	if err != nil {
		return nil, err
	}
	return &pb.AddBlockerResponse{Ticket: api.EncodeTicket(change.Ticket), Changed: change.Changed}, nil
}

func (*service) RemoveBlocker(ctx context.Context, r *pb.RemoveBlockerRequest) (*pb.RemoveBlockerResponse, error) {
	c := callerOf(ctx)
	change, err := c.store.RemoveBlocker(ctx, c.by, ident.TicketID(r.Ticket), ident.TicketID(r.Blocker))
	if err != nil {
		return nil, err
	}
	return &pb.RemoveBlockerResponse{Ticket: api.EncodeTicket(change.Ticket), Changed: change.Changed}, nil
}

func (*service) GetWorkflow(ctx context.Context, r *pb.GetWorkflowRequest) (*pb.GetWorkflowResponse, error) {
	w, err := callerOf(ctx).store.GetWorkflow(ctx, ident.TicketID(r.Ticket))
	if err != nil {
		return nil, err
	}
	return &pb.GetWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil
}

func (*service) ListWorkflows(ctx context.Context, r *pb.ListWorkflowsRequest) (*pb.ListWorkflowsResponse, error) {
	rows, err := callerOf(ctx).store.ListWorkflows(ctx, r.GetIncludeFinished())
	if err != nil {
		return nil, err
	}
	out := make([]*pb.Workflow, 0, len(rows))
	for _, w := range rows {
		out = append(out, api.EncodeWorkflow(w))
	}
	return &pb.ListWorkflowsResponse{Workflows: out}, nil
}

func (*service) EnsureWorkflow(ctx context.Context, r *pb.EnsureWorkflowRequest) (*pb.EnsureWorkflowResponse, error) {
	c := callerOf(ctx)
	w, err := c.store.EnsureWorkflow(ctx, c.by, api.DecodeWorkflow(r.Workflow))
	if err != nil {
		return nil, err
	}
	return &pb.EnsureWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil
}

func (*service) ImportWorkflow(ctx context.Context, r *pb.ImportWorkflowRequest) (*pb.ImportWorkflowResponse, error) {
	c := callerOf(ctx)
	w, err := c.store.ImportWorkflow(ctx, c.by, api.DecodeWorkflow(r.Workflow))
	if err != nil {
		return nil, err
	}
	return &pb.ImportWorkflowResponse{Workflow: api.EncodeWorkflow(w)}, nil
}

func (*service) ChangeWorkflow(ctx context.Context, r *pb.ChangeWorkflowRequest) (*pb.ChangeWorkflowResponse, error) {
	c := callerOf(ctx)
	res, err := c.store.ChangeWorkflow(ctx, c.by, ident.TicketID(r.Ticket), api.DecodeWorkflowChange(r.Change))
	if err != nil {
		return nil, err
	}
	return &pb.ChangeWorkflowResponse{Result: api.EncodeWorkflowResult(res)}, nil
}

func (*service) RecordWorkflowProgress(ctx context.Context, r *pb.RecordWorkflowProgressRequest) (*pb.RecordWorkflowProgressResponse, error) {
	c := callerOf(ctx)
	// The machine is the token's, never a value the request asks to act as:
	// only the host holding the ticket's claim may record its progress.
	wf, err := c.store.RecordWorkflowProgress(ctx, c.by, ident.TicketID(r.Ticket), c.token.Machine, &tickets.WorkflowProgress{
		DeliveredMessageID: r.DeliveredMessageId, AppliedEffects: r.AppliedEffects,
	})
	if err != nil {
		return nil, err
	}
	return &pb.RecordWorkflowProgressResponse{Workflow: api.EncodeWorkflow(wf)}, nil
}

func (*service) ClaimTicket(ctx context.Context, r *pb.ClaimTicketRequest) (*pb.ClaimTicketResponse, error) {
	c := callerOf(ctx)
	t, err := c.store.Claim(ctx, c.by, ident.TicketID(r.Id), &tickets.Machine{ID: ident.MachineID(r.Machine), Provides: r.Provides})
	if err != nil {
		return nil, err
	}
	return &pb.ClaimTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) ReleaseTicket(ctx context.Context, r *pb.ReleaseTicketRequest) (*pb.ReleaseTicketResponse, error) {
	c := callerOf(ctx)
	t, err := c.store.Release(ctx, c.by, ident.TicketID(r.Id), ident.MachineID(r.Machine))
	if err != nil {
		return nil, err
	}
	return &pb.ReleaseTicketResponse{Ticket: api.EncodeTicket(t)}, nil
}

func (*service) AckEvents(ctx context.Context, r *pb.AckEventsRequest) (*pb.AckEventsResponse, error) {
	return &pb.AckEventsResponse{}, callerOf(ctx).store.Handled(ctx, tickets.Cursor(r.UpTo))
}

// FollowEvents sends the feed until the caller goes, its token is revoked
// or the server stops: the kit ends it for the last two.
func (*service) FollowEvents(ctx context.Context, r *pb.FollowEventsRequest, out pb.TicketingServiceFollowEventsServerStream) error {
	feed, err := callerOf(ctx).store.Follow(ctx, tickets.Cursor(r.After), tickets.Cursor(r.Handled))
	if err != nil {
		return err
	}
	return rpc.ServeFeed(ctx, out.Send, &rpc.Feed[*pb.FollowEventsResponse]{
		Heartbeat: func() *pb.FollowEventsResponse {
			beat := &pb.Heartbeat{EverySeconds: int32(rpc.DefaultHeartbeat.Seconds())}
			return &pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Heartbeat{Heartbeat: beat}}
		},
		Next: func(ctx context.Context) ([]*pb.FollowEventsResponse, <-chan struct{}, error) {
			events, wake, err := feed.Next(ctx)
			batch := make([]*pb.FollowEventsResponse, len(events))
			for i := range events {
				batch[i] = &pb.FollowEventsResponse{Message: &pb.FollowEventsResponse_Event{Event: api.EncodeEvent(&events[i])}}
			}
			return batch, wake, err
		},
	})
}
