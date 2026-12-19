package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"google.golang.org/protobuf/proto"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
)

func stamp(n int64) string { return sqlitex.Nanos.Decode(n).Format(time.RFC3339Nano) }

func size(n uint32) int {
	if n == 0 {
		return 50
	}
	return int(min(n, conversation.MaxPage))
}

func message(m *conversation.Message) *pb.ChatMessage {
	out := &pb.ChatMessage{Id: m.ID, Role: m.Role, Body: reads.Display(m.Body), SentAt: stamp(m.SentAt), TurnId: m.TurnID}
	if m.Role == "user" {
		out.RequestId = m.RequestID
		for k, v := range actions {
			if v == m.Action {
				out.Action = k
			}
		}
	}
	for _, a := range m.Artifacts {
		out.Artifacts = append(out.Artifacts, &pb.ArtifactRef{RevisionId: a.RevisionID})
	}
	return out
}

func (s *Service) ListChats(ctx context.Context, r *connect.Request[pb.ListChatsRequest]) (*connect.Response[pb.ListChatsResponse], error) {
	m := r.Msg
	f := conversation.Filter{AllScopes: m.Scope == nil, Scope: scopeOf(m.Scope), Archived: m.Archived, PinnedOnly: m.PinnedOnly, Search: m.Search}
	if len(m.Search) > 1024 {
		return nil, rpcError(conversation.ErrInvalid)
	}
	var after *conversation.Cursor
	if m.PageToken != "" {
		data, err := base64.RawURLEncoding.DecodeString(m.PageToken)
		after = &conversation.Cursor{}
		if err != nil || json.Unmarshal(data, after) != nil {
			return nil, rpcError(conversation.ErrInvalid)
		}
	}
	page, err := s.History.List(ctx, f, after, size(m.PageSize))
	if err != nil {
		return nil, rpcError(err)
	}
	out := &pb.ListChatsResponse{Chats: sqlitex.MapRows(page.Items, s.view)}
	if page.Next != nil {
		data, err := json.Marshal(page.Next)
		if err != nil {
			return nil, rpcError(err)
		}
		out.NextPageToken = base64.RawURLEncoding.EncodeToString(data)
	}
	return connect.NewResponse(out), nil
}

func (s *Service) GetChat(ctx context.Context, r *connect.Request[pb.GetChatRequest]) (*connect.Response[pb.GetChatResponse], error) {
	m := r.Msg
	if m.Id <= 0 || m.Before < 0 {
		return nil, rpcError(conversation.ErrInvalid)
	}
	page, err := s.History.Snapshot(ctx, m.Id, m.Before, size(m.PageSize))
	if err != nil {
		return nil, rpcError(err)
	}
	out := &pb.GetChatResponse{Chat: s.view(page.Chat), Messages: sqlitex.MapRows(page.Messages, message), Older: page.Older}
	if n := len(page.Messages); n > 0 {
		out.Cursor = page.Messages[n-1].ID
	}
	return connect.NewResponse(out), nil
}

func (s *Service) FollowChat(ctx context.Context, r *connect.Request[pb.FollowChatRequest], stream *connect.ServerStream[pb.FollowChatResponse]) error {
	id, after := r.Msg.Id, r.Msg.After
	if id <= 0 || after < 0 {
		return rpcError(conversation.ErrInvalid)
	}
	var previous *pb.Chat
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()
	for {
		wake := s.History.Changes.Wait()
		page, err := s.History.Snapshot(ctx, id, after, 0)
		if err != nil {
			return rpcError(err)
		}
		view := s.view(page.Chat)
		if n := len(page.Messages); n != 0 {
			after = page.Messages[n-1].ID
		}
		// The database notifier is shared. Don't send a checkpoint for
		// every change in a different chat.
		if len(page.Messages) > 0 || !proto.Equal(view, previous) {
			batch := &pb.FollowChatResponse{Chat: view, Messages: sqlitex.MapRows(page.Messages, message), Cursor: after}
			if err := stream.Send(batch); err != nil {
				return err
			}
			previous = view
		}
		if len(page.Messages) == conversation.BatchSize {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-heartbeat.C:
			previous = nil
		}
	}
}
