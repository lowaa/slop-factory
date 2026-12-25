package chat

import (
	"context"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/orchestrator"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

var actions = map[pb.PromptAction]string{
	pb.PromptAction_PROMPT_ACTION_SEND:     orchestrator.Send,
	pb.PromptAction_PROMPT_ACTION_CONTINUE: orchestrator.Continue,
	pb.PromptAction_PROMPT_ACTION_QUEUE:    orchestrator.Queue,
	pb.PromptAction_PROMPT_ACTION_STEER:    orchestrator.Steer,
	pb.PromptAction_PROMPT_ACTION_JOIN:     orchestrator.Join,
}

func prompt(m *pb.SendPromptRequest) (*conversation.Send, error) {
	a := actions[m.Action]
	targeted := a == orchestrator.Queue || a == orchestrator.Steer || a == orchestrator.Join
	if a == "" || m.Id <= 0 || m.TurnId < 0 || targeted != (m.TurnId > 0) || !requestID(m.RequestId) {
		return nil, conversation.ErrInvalid
	}
	if (len(m.Artifacts) == 0 && strings.TrimSpace(m.Text) == "") || strings.ContainsRune(m.Text, 0) {
		return nil, conversation.ErrInvalid
	}
	if a == orchestrator.Join && len(m.Artifacts) > 0 {
		return nil, conversation.ErrInvalid
	}
	refs, err := References(m.Artifacts)
	if err != nil {
		return nil, err
	}
	return &conversation.Send{Artifacts: refs, RequestID: m.RequestId, Role: "user", Body: m.Text, Action: a, TurnID: m.TurnId}, nil
}

func (s *Service) SendPrompt(ctx context.Context, r *pb.SendPromptRequest) (*pb.SendPromptResponse, error) {
	m, err := prompt(r)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := s.deliver(ctx, r.Id, m)
	if err != nil {
		return nil, rpcError(err)
	}
	return &pb.SendPromptResponse{MessageId: id}, nil
}

type attempt struct {
	chat int64
	key  string
}

// Wait for an in-flight admission with this key before checking the durable
// receipt. Competing tabs can submit the same retry before either commits.
func (s *Service) deliver(ctx context.Context, id int64, m *conversation.Send) (int64, error) {
	key := attempt{id, m.RequestID}
	done := make(chan struct{})
	for {
		prior, loaded := s.pending.LoadOrStore(key, done)
		if !loaded {
			break
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-prior.(chan struct{}):
		}
	}
	defer func() { s.pending.Delete(key); close(done) }()
	if existing, err := s.History.Receipt(ctx, id, m); existing != 0 || err != nil {
		return existing, err
	}
	var err error
	if m.TurnID != 0 {
		err = s.Runtime.Direct(ctx, ident.UserPrincipal(), id, m)
	} else {
		_, err = s.Runtime.Submit(ctx, ident.UserPrincipal(), orchestrator.Prompt{ConversationID: id, RequestID: m.RequestID, Text: m.Body, Artifacts: m.Artifacts, Continue: m.Action == orchestrator.Continue})
	}
	if err != nil {
		return 0, err
	}
	return s.History.Receipt(ctx, id, m)
}

func (s *Service) StopTurn(_ context.Context, r *pb.StopTurnRequest) (*pb.StopTurnResponse, error) {
	if r.Id <= 0 || r.TurnId <= 0 {
		return nil, rpcError(conversation.ErrInvalid)
	}
	if err := s.Runtime.StopTurn(ident.UserPrincipal(), r.Id, r.TurnId); err != nil {
		return nil, rpcError(err)
	}
	return &pb.StopTurnResponse{}, nil
}
