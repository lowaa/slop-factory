package scripted

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lowaa/slop-factory/harness/testfifo"
)

// LongCommand is a shell command for a scripted model to run that lasts
// until the test releases it: it reads a line from a FIFO, so it blocks
// until the test writes a marker there, and the marker in a later request's
// tool results says which request delivered its result. A real tool call's
// length is then the test's to decide, with no sleep on either side.
type LongCommand struct {
	fifo   *testfifo.FIFO
	marker string
}

// NewLongCommand makes the n'th long command's FIFO in dir. Each n has its
// own FIFO and marker.
func NewLongCommand(dir string, n int) (*LongCommand, error) {
	fifo, err := testfifo.Make(filepath.Join(dir, fmt.Sprintf("long-%d.fifo", n)))
	if err != nil {
		return nil, fmt.Errorf("scripted: %w", err)
	}
	return &LongCommand{fifo: fifo, marker: fmt.Sprintf("long-tool-%d-released", n)}, nil
}

// Command is the shell command to script. It reads one line, not to the
// end: the FIFO's writer stays open (testfifo.Send).
func (l *LongCommand) Command() string { return "head -n 1 " + shellQuote(l.fifo.Path()) }

// Marker is what the command prints once released: its tool result.
func (l *LongCommand) Marker() string { return l.marker }

// Release writes the marker to the FIFO. Opening it for writing waits for
// the command to open it for reading, so it is also the point at which the
// tool is known to be running.
func (l *LongCommand) Release(ctx context.Context) error {
	if err := l.fifo.Send(ctx, l.marker); err != nil {
		return fmt.Errorf("scripted: the long tool never read its FIFO: %w", err)
	}
	return nil
}

// Unblock ends a command still waiting on the FIFO, so a test that never
// released it (an interrupt, a forced stop) leaves no process behind, should
// the harness have left it running, and lets go of the FIFO once its reader
// has gone. With no reader there is nothing to wait for.
func (l *LongCommand) Unblock(ctx context.Context) error {
	defer func() { _ = l.fifo.Close() }()
	if _, err := l.fifo.Offer("cleanup"); err != nil && !errors.Is(err, testfifo.ErrOpen) {
		return fmt.Errorf("scripted: %w", err)
	}
	if err := l.fifo.Unread(ctx); err != nil {
		return fmt.Errorf("scripted: the long tool's command never took its line: %w", err)
	}
	return nil
}

// shellQuote is s as one POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
