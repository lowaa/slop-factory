package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/stretchr/testify/require"
)

func TestCancelledRetryLeavesOriginalAdmissionAlone(t *testing.T) {
	t.Parallel()
	s := &Service{}
	key := attempt{chat: 1, key: "same"}
	pending := make(chan struct{})
	s.pending.Store(key, pending)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.SendPrompt(ctx, connect.NewRequest(&pb.SendPromptRequest{
		Id: key.chat, RequestId: key.key, Action: pb.PromptAction_PROMPT_ACTION_SEND, Text: "question",
	}))
	require.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
	original, ok := s.pending.Load(key)
	require.True(t, ok)
	require.Equal(t, pending, original)
	select {
	case <-pending:
		t.Fatal("retry released another caller's admission")
	default:
	}
}
