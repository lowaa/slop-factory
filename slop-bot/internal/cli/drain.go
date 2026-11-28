package cli

import (
	"io"
	"os"
	"time"

	"golang.org/x/term"
)

// drainWait bounds waiting for the terminal to take what was written: a
// terminal that has stopped reading mustn't hold the attach.
const drainWait = 2 * time.Second

// drainTerminals waits until each writer that is a terminal has handed on
// what was written to it. A TUI taking over the terminal may flush its
// output queue (tmux does, tcflush(TCOFLUSH), as it sets raw mode), which
// drops whatever the person's terminal hasn't read yet: the attach's own
// banner, here. On macOS a drain waits for the terminal's reader; on Linux
// a pty's drain returns at once.
func drainTerminals(ws ...io.Writer) {
	for _, w := range ws {
		f, ok := w.(*os.File)
		if !ok || !term.IsTerminal(int(f.Fd())) {
			continue
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = drainTerminal(int(f.Fd()))
		}()
		select {
		case <-done:
		case <-time.After(drainWait):
			// Left blocked in the kernel: the process exits with the
			// attach, and the TUI is started regardless.
			return
		}
	}
}
