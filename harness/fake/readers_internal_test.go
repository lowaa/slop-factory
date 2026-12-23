package fake

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
)

// Once the run is over, a reader with a message nobody will take lets go
// of it and ends, rather than waiting for ever: in the test's process,
// nothing else would end it.
func TestTheReadersEndWithTheRun(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(over <-chan struct{}) func() bool{
		"stdin": func(over <-chan struct{}) func() bool {
			ch := readStdin(strings.NewReader(`{"op":"hello"}`+"\n"), over)
			return func() bool { _, ok := <-ch; return ok }
		},
		"commands": func(over <-chan struct{}) func() bool {
			ch := readCommands(strings.NewReader(`{"cmd":"text"}`), over)
			return func() bool { _, ok := <-ch; return ok }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				over := make(chan struct{})
				next := start(over)
				// The reader is now blocked handing its message on.
				synctest.Wait()
				close(over)
				// It has ended, so nothing is handed on and its channel
				// is closed.
				synctest.Wait()
				assert.False(t, next(), "the message was let go")
			})
		})
	}
}
