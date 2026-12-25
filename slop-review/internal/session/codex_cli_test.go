package session

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexVendor(t *testing.T) {
	v := CodexVendor{}
	var schema map[string]any
	require.NoError(t, json.Unmarshal(v.Schema(), &schema))
	assert.Equal(t, false, schema["additionalProperties"], "Codex only accepts the strict form")
	assert.False(t, v.RanModel([]string{"gpt-5.6-luna-mini"}, "gpt-5.6-luna"), "Codex has no aliases: a longer name is another model")
}
