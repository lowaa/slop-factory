package session

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/review"
)

func TestClaudeVendor(t *testing.T) {
	v := ClaudeVendor{}
	assert.Contains(t, v.ToolNotes("/repo"), "cd /repo &&", "the notes must say where the repository is")
	want, err := json.Marshal(review.SubmitReviewTool.Parameters)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(v.Schema()))
	assert.True(t, v.RanModel([]string{"claude-opus-5-5"}, "opus"), "an alias matches the model it resolved to")
}
