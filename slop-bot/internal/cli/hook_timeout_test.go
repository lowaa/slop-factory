package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
)

// The daemon's answer to a merge can wait on the forge; if that wait ran
// past the hook's, the hook would decide alone and tell the agent the wrong
// thing. The margin leaves room for the rest of the daemon's answer.
func TestTheGuardsForgeBoundIsBelowTheHooksWait(t *testing.T) {
	t.Parallel()
	assert.LessOrEqual(t, mergeguard.DefaultProveTimeout+2*time.Second, hookAskTimeout)
}
