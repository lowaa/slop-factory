package chat

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"sync"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/orchestrator"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/tickets"
	"google.golang.org/protobuf/proto"
)

type Service struct {
	History *conversation.Service
	Runtime *orchestrator.Runtime
	Current func() *config.Config
	Driver  func(string, *config.HarnessConfig) harness.AIHarness
	pending sync.Map
}

func rpcError(err error) error {
	switch {
	case errors.Is(err, artifact.ErrInvalid), errors.Is(err, conversation.ErrInvalid), errors.Is(err, agentspec.ErrInvalid), errors.Is(err, tickets.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, conversation.ErrInvalid)
	case errors.Is(err, artifact.ErrMissing), errors.Is(err, conversation.ErrMissing), errors.Is(err, tickets.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, conversation.ErrMissing)
	case errors.Is(err, conversation.ErrConflict):
		return connect.NewError(connect.CodeAlreadyExists, conversation.ErrConflict)
	case errors.Is(err, conversation.ErrCursor):
		return connect.NewError(connect.CodeOutOfRange, conversation.ErrCursor)
	case errors.Is(err, orchestrator.ErrCapacity):
		return connect.NewError(connect.CodeResourceExhausted, errors.New("no available turn or queue slot"))
	case errors.Is(err, orchestrator.ErrContinuation):
		return connect.NewError(connect.CodeFailedPrecondition, orchestrator.ErrContinuation)
	case errors.Is(err, orchestrator.ErrWorkspace), errors.Is(err, orchestrator.ErrDriver):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("workspace or harness unavailable"))
	case errors.Is(err, conversation.ErrUnavailable), errors.Is(err, harness.ErrExited), errors.Is(err, orchestrator.ErrSteer):
		return connect.NewError(connect.CodeFailedPrecondition, conversation.ErrUnavailable)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	default:
		return connect.NewError(connect.CodeUnavailable, errors.New("chat unavailable"))
	}
}

// The patterns here are compiled when first used: every CLI call links this
// package, and a bounded repeat takes long enough to compile to slow a hook.
var requestID = lazyPattern(`^[a-zA-Z0-9_-]{1,128}$`)

func lazyPattern(expr string) func(string) bool {
	re := sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
	return func(s string) bool { return re().MatchString(s) }
}

func scopeOf(scope *pb.ChatScope) conversation.Scope {
	return conversation.Scope{Kind: scope.GetKind(), Target: scope.GetTarget()}
}

func (s *Service) CreateChat(ctx context.Context, r *connect.Request[pb.CreateChatRequest]) (*connect.Response[pb.CreateChatResponse], error) {
	m := r.Msg
	scope := scopeOf(m.Scope)
	if !scope.Valid() || !requestID(m.RequestId) || len(m.Title) > 512 {
		return nil, rpcError(conversation.ErrInvalid)
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, rpcError(conversation.ErrInvalid)
	}
	in := &conversation.New{RequestID: m.RequestId, Fingerprint: fmt.Sprintf("%x", sha256.Sum256(data)), Scope: scope, Title: m.Title}
	row, err := s.History.Creation(ctx, in)
	if err != nil {
		return nil, rpcError(err)
	}
	if row == nil {
		settings, err := s.settings(ctx, scope, m.Settings)
		if err != nil {
			return nil, rpcError(err)
		}
		in.Settings = *settings
		row, err = s.History.Create(ctx, in)
		if err != nil {
			return nil, rpcError(err)
		}
	}
	return connect.NewResponse(&pb.CreateChatResponse{Chat: s.view(row)}), nil
}

func (s *Service) UpdateChat(ctx context.Context, r *connect.Request[pb.UpdateChatRequest]) (*connect.Response[pb.UpdateChatResponse], error) {
	m := r.Msg
	if m.Id <= 0 || len(m.GetTitle()) > 512 || (m.Title == nil && m.Pinned == nil && m.Archived == nil && m.Settings == nil) {
		return nil, rpcError(conversation.ErrInvalid)
	}
	change := &conversation.Change{Title: m.Title, Pinned: m.Pinned, Archived: m.Archived}
	if m.Settings != nil {
		row, err := s.History.Get(ctx, m.Id)
		if err != nil {
			return nil, rpcError(err)
		}
		change.Settings, err = s.settings(ctx, conversation.Scope{Kind: row.Scope, Target: row.Target}, m.Settings)
		if err != nil {
			return nil, rpcError(err)
		}
	}
	if err := s.History.Update(ctx, m.Id, change); err != nil {
		return nil, rpcError(err)
	}
	row, err := s.History.Get(ctx, m.Id)
	if err != nil {
		return nil, rpcError(err)
	}
	return connect.NewResponse(&pb.UpdateChatResponse{Chat: s.view(row)}), nil
}
