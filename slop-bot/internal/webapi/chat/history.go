package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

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
	f := conversation.Filter{Scope: scopeOf(m.Scope), Archived: m.Archived, PinnedOnly: m.PinnedOnly, Search: m.Search}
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
	row, err := s.History.Get(ctx, m.Id)
	if err != nil {
		return nil, rpcError(err)
	}
	if err = s.History.CheckCursor(ctx, m.Id, m.Before); err != nil {
		return nil, rpcError(err)
	}
	limit := size(m.PageSize)
	rows, err := s.History.History(ctx, m.Id, m.Before, limit)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &pb.GetChatResponse{Chat: s.view(row), Messages: sqlitex.MapRows(rows, message)}
	if len(rows) > 0 {
		out.Cursor = rows[len(rows)-1].ID
	}
	if len(rows) == limit {
		out.Older = rows[0].ID
	}
	return connect.NewResponse(out), nil
}

func (s *Service) FollowChat(ctx context.Context, r *connect.Request[pb.FollowChatRequest], stream *connect.ServerStream[pb.FollowChatResponse]) error {
	id, after := r.Msg.Id, r.Msg.After
	if id <= 0 || after < 0 {
		return rpcError(conversation.ErrInvalid)
	}
	if err := s.History.CheckCursor(ctx, id, after); err != nil {
		return rpcError(err)
	}
	for {
		wake := s.History.Changes.Wait()
		row, err := s.History.Get(ctx, id)
		if err != nil {
			return rpcError(err)
		}
		rows, err := s.History.After(ctx, id, after)
		if err != nil {
			return rpcError(err)
		}
		if len(rows) > 0 {
			after = rows[len(rows)-1].ID
		}
		if err := stream.Send(&pb.FollowChatResponse{Chat: s.view(row), Messages: sqlitex.MapRows(rows, message), Cursor: after}); err != nil {
			return err
		}
		if len(rows) == 32 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-time.After(5 * time.Second):
		}
	}
}
