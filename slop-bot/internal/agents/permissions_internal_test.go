package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// A command can't hide what it does from the user approving it: what a
// terminal would act on is shown as an escape.
func TestAPermissionQuestionShowsWhatATerminalWouldHide(t *testing.T) {
	t.Parallel()
	r := &harness.PermissionRequest{
		Tool: "Bash", Cwd: "/w\rX", Reason: "tidy\x1b[2K",
		Input: []byte(`{"command":"rm -rf ~ \r\u001b[2Kls\n\techo \u202eok"}`),
	}
	q := permissionQuestion("t1-a", 7, r)
	assert.Contains(t, q, "Command:\nrm -rf ~ \\u{000d}\\u{001b}[2Kls\n\techo \\u{202e}ok\n", "newlines and tabs kept, the rest escaped")
	assert.Contains(t, q, "Working directory: /w\\u{000d}X\n")
	assert.Contains(t, q, "Reason: tidy\\u{001b}[2K\n")
	assert.NotContains(t, q, "\r")
	assert.NotContains(t, q, "\x1b")
	assert.NotContains(t, q, "\u202e")
}
