package versions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseFindsTheFirstDottedVersion(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"git version 2.55.0": "2.55.0", "codex-cli 0.172.0": "0.172.0", "2.1.332 (Claude Code)": "2.1.332", "tmux 3.4a": "3.4",
	} {
		got, ok := Parse(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	_, ok := Parse("no version here")
	assert.False(t, ok)
}

func TestARangeIsMinInclusiveBelowExclusive(t *testing.T) {
	t.Parallel()
	r := Range{Min: "2.1.332", Below: "2.2"}
	assert.True(t, r.Contains("2.1.332"))
	assert.True(t, r.Contains("2.1.400"), "numerically, not as text")
	assert.False(t, r.Contains("2.1.99"))
	assert.False(t, r.Contains("2.2.0"))
	assert.True(t, Range{Min: "3.4"}.Contains("9"))
	assert.True(t, Range{}.Contains("0.0.1"), "the zero Range is untested")
	assert.Equal(t, "2.1.332 up to 2.2", r.String())
	assert.Equal(t, "3.4 or later", Range{Min: "3.4"}.String())
}
