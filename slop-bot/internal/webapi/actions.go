package webapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func invalidAction() error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New("missing or invalid action fields"))
}

func actionError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, tickets.ErrInvalid):
		return invalidAction()
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrNoAsk), errors.Is(err, agents.ErrNotPending),
		errors.Is(err, agents.ErrTicketEnded), errors.Is(err, agents.ErrNotInDiscussion), errors.Is(err, tickets.ErrNotFound),
		errors.Is(err, tickets.ErrVersionChanged), errors.Is(err, tickets.ErrStatusChanged):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("target or request changed, refresh"))
	default:
		return connect.NewError(connect.CodeUnavailable, errors.New("outcome unconfirmed"))
	}
}

func validRequest(id string) bool { return len(id) <= 128 && strings.TrimSpace(id) != "" }

func (s *service) SendMessage(ctx context.Context, r *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error) {
	m := r.Msg
	if !validRequest(m.RequestId) || m.Agent == "" || strings.TrimSpace(m.Text) == "" {
		return nil, invalidAction()
	}
	id, err := s.actions.Manager.SendMessage(ctx, ident.UserPrincipal(), &state.UserMessage{RequestID: m.RequestId, Agent: ident.AgentID(m.Agent), Body: m.Text})
	if err != nil {
		return nil, actionError(err)
	}
	return connect.NewResponse(&pb.SendMessageResponse{MessageId: id}), nil
}

func (s *service) AnswerQuestion(ctx context.Context, r *connect.Request[pb.AnswerQuestionRequest]) (*connect.Response[pb.AnswerQuestionResponse], error) {
	m := r.Msg
	if !validRequest(m.RequestId) || m.Agent == "" || m.AskId <= 0 || strings.TrimSpace(m.Text) == "" {
		return nil, invalidAction()
	}
	id, err := s.actions.Manager.AnswerQuestion(ctx, ident.UserPrincipal(), &state.UserMessage{RequestID: m.RequestId, Agent: ident.AgentID(m.Agent), Body: m.Text}, m.AskId)
	if err != nil {
		return nil, actionError(err)
	}
	return connect.NewResponse(&pb.AnswerQuestionResponse{MessageId: id}), nil
}

type Actions struct{ Manager *agents.Manager }

type command interface {
	proto.Message
	GetRequestId() string
}

func (s *service) decide(ctx context.Context, m command, run func(context.Context, *state.Decision) error) error {
	if !validRequest(m.GetRequestId()) {
		return invalidAction()
	}
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return invalidAction()
	}
	digest := sha256.Sum256(append([]byte(m.ProtoReflect().Descriptor().FullName()+"\x00"), body...))
	receipt := &state.Decision{RequestID: m.GetRequestId(), Digest: digest[:]}
	if target, ok := m.(interface{ GetAgent() string }); ok {
		receipt.AgentID = target.GetAgent()
	}
	if target, ok := m.(interface{ GetTicket() string }); ok {
		receipt.TicketID = target.GetTicket()
	}
	replay, err := s.Messages.BeginDecision(ctx, receipt)
	if err != nil || replay {
		return actionError(err)
	}
	// Losing the response must not interrupt confirmation of an external effect.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err = actionError(run(ctx, receipt))
	if code := connect.CodeOf(err); code == connect.CodeFailedPrecondition || code == connect.CodeInvalidArgument {
		if writeErr := s.Messages.FinishDecision(ctx, receipt, false); writeErr != nil {
			return actionError(writeErr)
		}
	}
	return err
}

func (s *service) ResolveDiscussion(ctx context.Context, r *connect.Request[pb.ResolveDiscussionRequest]) (*connect.Response[pb.ResolveDiscussionResponse], error) {
	m := r.Msg
	if m.Ticket == "" || m.Version == "" || strings.TrimSpace(m.Resolution) == "" || strings.ContainsRune(m.Resolution, 0) {
		return nil, invalidAction()
	}
	err := s.decide(ctx, m, func(ctx context.Context, d *state.Decision) error {
		if err := s.actions.Manager.ResolveCurrentDiscussion(ctx, ident.UserPrincipal(), ident.TicketID(m.Ticket), m.Version, m.Resolution); err != nil {
			return err
		}
		return s.Messages.FinishDecision(ctx, d, true)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.ResolveDiscussionResponse{}), nil
}

func (s *service) ApproveMerge(ctx context.Context, r *connect.Request[pb.ApproveMergeRequest]) (*connect.Response[pb.ApproveMergeResponse], error) {
	m := r.Msg
	since, err := time.Parse(time.RFC3339Nano, m.WaitingSince)
	if err != nil || m.Ticket == "" || m.Agent == "" || m.Version == "" {
		return nil, invalidAction()
	}
	err = s.decide(ctx, m, func(ctx context.Context, d *state.Decision) error {
		a := &state.MergeApproval{Agent: ident.AgentID(m.Agent), Ticket: ident.TicketID(m.Ticket), Since: since, WaitID: m.WaitId, Receipt: d}
		return s.actions.Manager.ApproveWaitingMerge(ctx, ident.UserPrincipal(), a, m.Version)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.ApproveMergeResponse{}), nil
}

func (s *service) permission(ctx context.Context, agent string, id int64) (*pb.GetPermissionResponse, error) {
	ask, err := s.Messages.GetAsk(ctx, id)
	if err != nil {
		return nil, err
	}
	if ask.Permission == nil || ask.ClosedAt != nil || string(ask.From) != agent {
		return nil, state.ErrConflict
	}
	a, err := s.Service.Agents.Get(ctx, ident.AgentID(agent))
	if err != nil {
		return nil, err
	}
	if a.EndedAt != nil {
		return nil, state.ErrConflict
	}
	return reads.Permission(ask.Permission, a.Worktrees), nil
}

func (s *service) GetPermission(ctx context.Context, r *connect.Request[pb.GetPermissionRequest]) (*connect.Response[pb.GetPermissionResponse], error) {
	out, err := s.permission(ctx, r.Msg.Agent, r.Msg.AskId)
	if err != nil {
		return nil, actionError(err)
	}
	return connect.NewResponse(out), nil
}

func (s *service) DecidePermission(ctx context.Context, r *connect.Request[pb.DecidePermissionRequest]) (*connect.Response[pb.DecidePermissionResponse], error) {
	m := r.Msg
	allow := m.GetAllow()
	if m.Agent == "" || m.AskId <= 0 || m.Allow == nil {
		return nil, invalidAction()
	}
	err := s.decide(ctx, m, func(ctx context.Context, d *state.Decision) error {
		detail, err := s.permission(ctx, m.Agent, m.AskId)
		if err != nil {
			return err
		}
		if allow && !detail.CanAllow {
			return state.ErrConflict
		}
		if err = s.actions.Manager.AnswerPermission(ctx, ident.UserPrincipal(), m.AskId, allow, ""); err != nil {
			return err
		}
		return s.Messages.FinishDecision(ctx, d, true)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.DecidePermissionResponse{}), nil
}
