package rpcdriver

import (
	"testing"

	"github.com/lowaa/slop-factory/harness"
)

// Emit is ignored when there is nothing to apply or the conversation has been
// let go of, and it needs no turn state to do so.
func TestEmitIgnoresEmptyEventsAndALetGoConversation(t *testing.T) {
	t.Parallel()
	c := &Conversation{}
	c.emit(nil)

	detached := &Conversation{detached: true}
	detached.emit([]harness.Event{{Kind: harness.Text, Text: "late"}})

	ending := &Conversation{ending: true}
	ending.emit([]harness.Event{{Kind: harness.Text, Text: "late"}})
}
