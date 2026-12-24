package local

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestOnceReportsDigestEncodingFailure(t *testing.T) {
	ctx := tickets.WithRequestID(t.Context(), "bad")
	s, err := Open(ctx, &Options{Path: filepath.Join(t.TempDir(), "local.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	called := false
	err = s.write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := s.once(ctx, tx, []any{make(chan int)}, func() (*done, error) {
			called = true
			return &done{}, nil
		})
		return err
	})
	require.ErrorContains(t, err, "encoding request digest")
	assert.False(t, called, "the write must not run without a digest")
	_, err = encodeWorkflowEffects(make(chan int))
	require.Error(t, err)
}
