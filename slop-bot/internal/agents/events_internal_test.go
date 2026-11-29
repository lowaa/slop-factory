package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every kind of event the actor takes has its handler: a kind without one
// would panic the actor on its first arrival.
func TestEveryEventKindHasAHandler(t *testing.T) {
	t.Parallel()
	for k := evHarness; k <= evRecordFailed; k++ {
		assert.NotNil(t, eventHandlers[k], "kind %d", k)
	}
	assert.Len(t, eventHandlers, int(evRecordFailed))
}
