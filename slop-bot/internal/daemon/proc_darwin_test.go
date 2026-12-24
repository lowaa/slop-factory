//go:build darwin

package daemon

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAsPidRefusesValuesOutsideInt32(t *testing.T) {
	t.Parallel()
	_, ok := asPid(-1)
	assert.False(t, ok)
	_, ok = asPid(math.MaxInt32 + 1)
	assert.False(t, ok)
	pid, ok := asPid(42)
	assert.True(t, ok)
	assert.Equal(t, int32(42), pid)
	assert.False(t, (&startedProcess{pid: -1}).same())
}
