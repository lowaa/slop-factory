package shellwords

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoinQuotesEachWord(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `bash -lc "gh pr merge 'x y'"`, Join([]string{"bash", "-lc", "gh pr merge 'x y'"}))
	assert.Equal(t, "a\x00b", Join([]string{"a\x00b"}), "what bash can't quote is kept, for reading")
}

func TestCommandRefusesWhatBashCantQuote(t *testing.T) {
	t.Parallel()
	got, err := Command([]string{"/bin/slop bot", "hook"})
	require.NoError(t, err)
	assert.Equal(t, "'/bin/slop bot' hook", got)
	_, err = Command([]string{"a\x00b"})
	assert.Error(t, err)
}
