package state

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A scope left unset must not close an agent's permission asks with the rest.
func TestTheZeroValueIsNoAskScope(t *testing.T) {
	t.Parallel()
	assert.NotContains(t, []askScope{questions, allAsks}, askScope(0))
}
