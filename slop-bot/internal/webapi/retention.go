package webapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

type Retention struct{ Service *retention.Service }

func retentionError(err error) error {
	switch {
	case errors.Is(err, retention.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, retention.ErrInvalid)
	case errors.Is(err, retention.ErrEarly), errors.Is(err, retention.ErrStale):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	default:
		return connect.NewError(connect.CodeUnavailable, errors.New("retention unavailable"))
	}
}

func window(d time.Duration) string {
	const day = 24 * time.Hour
	if d == 0 {
		return "forever"
	}
	if d%day == 0 {
		return fmt.Sprintf("%d days", d/day)
	}
	return config.ShortDuration(d)
}

func (s *Retention) PreviewRetention(ctx context.Context, r *connect.Request[pb.PreviewRetentionRequest]) (*connect.Response[pb.PreviewRetentionResponse], error) {
	in := r.Msg
	plan, err := s.Service.Preview(ctx, retention.Scope{Kind: in.Kind, ID: in.Id, Days: in.Days})
	if err != nil {
		return nil, retentionError(err)
	}
	policy := &s.Service.Config.Retention
	out := &pb.PreviewRetentionResponse{Token: plan.Token, Automatic: plan.Automatic, DefaultWindow: window(policy.Default.D()), LinkedWindow: window(policy.Linked())}
	for _, g := range plan.Groups {
		item := &pb.RetentionGroup{Id: g.ID, Status: g.Status, Records: g.Records, Hold: g.Hold, Early: g.Early}
		if !g.Deadline.IsZero() {
			item.Deadline = g.Deadline.UTC().Format(time.RFC3339Nano)
		}
		out.Groups = append(out.Groups, item)
	}
	return connect.NewResponse(out), nil
}

func (s *Retention) ConfirmRetention(ctx context.Context, r *connect.Request[pb.ConfirmRetentionRequest]) (*connect.Response[pb.ConfirmRetentionResponse], error) {
	if err := s.Service.Confirm(ctx, r.Msg.Token, r.Msg.Action, r.Msg.ConfirmEarly); err != nil {
		return nil, retentionError(err)
	}
	return connect.NewResponse(&pb.ConfirmRetentionResponse{}), nil
}
