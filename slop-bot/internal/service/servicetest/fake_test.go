package servicetest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fake finds every command as named: no test's service command should
// depend on the machine's PATH.
func TestLookPathFindsEveryCommandAsNamed(t *testing.T) {
	t.Parallel()
	got, err := NewRunner().LookPath("systemctl")
	require.NoError(t, err)
	assert.Equal(t, "systemctl", got)
}
