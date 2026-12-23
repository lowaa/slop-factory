package media

import (
	"log/slog"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	webv1 "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

func TestAStoreFailureIsPrivate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := artifact.Open(t.Context(), &artifact.Options{
		Paths: &paths.Paths{Data: paths.Dir{Path: dir}}, Logger: slog.New(slog.DiscardHandler), MaxBytes: 1, TotalBytes: 1,
	})
	require.NoError(t, err)
	require.NoError(t, store.Close())
	s := &Service{Store: store}
	_, listErr := s.ListMedia(t.Context(), &webv1.ListMediaRequest{})
	_, getErr := s.GetMedia(t.Context(), &webv1.GetMediaRequest{Id: uuid.NewString()})
	for _, err := range []error{listErr, getErr} {
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
		assert.ErrorContains(t, err, "media unavailable")
		assert.NotContains(t, err.Error(), "closed")
	}
}
