package cli

import (
	"bytes"
	"io"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Draining hands what was written to a terminal on to its reader before
// the TUI starts: the banner reaches the person's screen, and the drain
// returns once it has. A writer that isn't a terminal is left alone.
func TestDrainingATerminalHandsItsOutputOn(t *testing.T) {
	t.Parallel()
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
	read := make(chan []byte, 1)
	go func() {
		b := make([]byte, 64)
		n, _ := io.ReadAtLeast(master, b, len("banner\r\n"))
		read <- b[:n]
	}()

	_, err = slave.Write([]byte("banner\r\n"))
	require.NoError(t, err)
	var notATerminal bytes.Buffer
	drainTerminals(&notATerminal, slave)
	assert.Contains(t, string(<-read), "banner")
	assert.Empty(t, notATerminal.String())
}
