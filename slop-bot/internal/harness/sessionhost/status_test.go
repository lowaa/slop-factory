package sessionhost_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/sessionhost"
	"github.com/lowaa/slop-factory/slop-bot/internal/testexec"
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
	testexec.WriteScript(t, bin, standInTmux)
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

// paneTmux answers display-message with the dead pane's fields from its
// status file: pane_dead_status and pane_dead_signal.
const paneTmux = `#!/bin/sh
dir=$(dirname "$0")
shift 5 # -L <socket> -f /dev/null -u
[ "$1" = display-message ] || exit 1
printf 's\t1\t%s\t0\n' "$(cat "$dir/status")"
`

// tmux writes a signal's name where libc has sys_signame (macOS, the BSDs)
// and its number where it hasn't (glibc).
func TestStatusOfADeadPaneOnEachPlatform(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		fields string
		want   int
	}{
		"exit code":         {"3\t", 3},
		"signal number":     {"\t15", 128 + 15},
		"signal name":       {"\tterm", 128 + 15},
		"other signal name": {"\tkill", 128 + 9},
		"unknown signal":    {"\tnosuchsignal", 128},
		"exit code 0":       {"0\t", 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			bin := filepath.Join(dir, "tmux")
			testexec.WriteScript(t, bin, paneTmux)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "status"), []byte(c.fields), 0o600))
			host, err := sessionhost.NewTmux(&sessionhost.TmuxOptions{Binary: bin, Socket: "s"})
			require.NoError(t, err)

			st, err := host.Status(ctxFor(t), "s")
			require.NoError(t, err)
			assert.Equal(t, &sessionhost.Status{Dead: true, ExitStatus: c.want}, st)
		})
	}
}
