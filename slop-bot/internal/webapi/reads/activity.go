package reads

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1/webv1connect"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const batchSize = 32

// FollowActivity reads one page at a time. A stalled write never holds
// a database reader or queues more pages in memory.
func (s *Service) FollowActivity(ctx context.Context, r *pb.FollowActivityRequest, stream webv1connect.WebServiceFollowActivityServerStream) error {
	after := r.After
	if after < 0 {
		return rpcError(tickets.ErrInvalid)
	}
	latest, err := s.Events.Latest(ctx)
	if err != nil {
		return rpcError(err)
	}
	if after > latest {
		return rpcError(errStale)
	}
	if err := stream.Send(&pb.FollowActivityResponse{Cursor: after}); err != nil {
		return err
	}
	for {
		events, err := s.wait(ctx, &after, "")
		if err != nil {
			return rpcError(err)
		}
		out := &pb.FollowActivityResponse{Cursor: after}
		for i := range events {
			out.Events = append(out.Events, activity(&events[i]))
			out.Cursor = events[i].Seq
		}
		if err := stream.Send(out); err != nil {
			return err
		}
		after = out.Cursor
	}
}

// Ticket edits and delayed transcript writes need not append a daemon
// event. Checkpoint idle streams too, well inside the HTTP write budget.
func (s *Service) wait(ctx context.Context, after *int64, agent ident.AgentID) ([]state.Event, error) {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		events, err := s.Events.Resume(wait, *after, batchSize)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, nil
		}
		if err != nil || agent == "" || slices.ContainsFunc(events, func(e state.Event) bool { return e.Agent == agent }) {
			return events, err
		}
		*after = events[len(events)-1].Seq
	}
}

func activity(e *state.Event) *pb.Activity {
	out := &pb.Activity{Seq: e.Seq, At: stamp(e.At), Kind: string(e.Type), Agent: string(e.Agent), Ticket: string(e.Ticket)}
	switch api.EventType(e.Type) {
	case api.EventState:
		var p api.StatePayload
		if json.Unmarshal(e.Payload, &p) == nil {
			out.State = display(p.To)
		}
	case api.EventToolStarted, api.EventToolEnded:
		var p api.HarnessPayload
		if json.Unmarshal(e.Payload, &p) == nil {
			out.Tool = display(p.Tool)
		}
	}
	return out
}
