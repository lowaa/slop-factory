package sessionhost_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
)

// standInTmux answers display-message as tmux 3.4 does for a pane whose
// SIGCHLD it lost: closed, with no exit status, until any later child (the
// run-shell) makes it reap the zombie. Every call is logged. A real tmux
// loses it only now and then (tmux 3.6 not at all), so only a stand-in
// reaches the recovery every run.
const standInTmux = `#!/bin/sh
dir=$(dirname "$0")
shift 5 # -L <socket> -f /dev/null -u
echo "$1" >> "$dir/calls"
case $1 in
run-shell) touch "$dir/reaped" ;;
display-message)
	if [ -e "$dir/reaped" ]; then
		printf 's\t1\t3\t\t0\n'
	else
		printf 's\t1\t\t\t0\n'
	fi ;;
*) exit 1 ;;
esac
`

// A pane closed without an exit status isn't dead yet: Status makes tmux
// reap it and reads again.
func TestStatusReapsAClosedPaneWithoutAnExitStatus(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "tmux")
	require.NoError(t, os.WriteFile(bin, []byte(standInTmux), 0o700)) // #nosec G306 -- the test's own executable
	host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Binary: bin, Socket: "s"})
	require.NoError(t, err)

	st, err := host.Status(ctxFor(t), "s")
	require.NoError(t, err)
	assert.True(t, st.Dead)
	assert.Equal(t, 3, st.ExitStatus)
	calls, err := os.ReadFile(filepath.Join(dir, "calls")) // #nosec G304 -- the test's own file
	require.NoError(t, err)
	assert.Equal(t, []string{"display-message", "run-shell", "display-message"}, strings.Fields(string(calls)))
}
