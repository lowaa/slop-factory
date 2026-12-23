package webapi

import (
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/stretchr/testify/assert"
)

func TestRetentionPresentation(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "forever", window(0))
	assert.Equal(t, "90 days", window(90*24*time.Hour))
	assert.Equal(t, "2h", window(2*time.Hour))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(retentionError(retention.ErrInvalid)))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(retentionError(retention.ErrStale)))
	assert.NotContains(t, retentionError(errors.New("private")).Error(), "private")
}
