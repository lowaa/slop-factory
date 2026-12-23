package rpcdriver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A line already read as the session is let go of is the next daemon's: it
// isn't decoded (this conversation has no codec to do it), or marked read.
func TestALineReadAsTheSessionIsLetGoOfIsLeft(t *testing.T) {
	t.Parallel()
	c := &Conversation{lines: make(chan stdoutLine, 1), detached: true}
	c.lines <- stdoutLine{b: []byte("late"), end: 4}
	close(c.lines)
	c.dispatch()
	assert.Zero(t, c.pos)
}
