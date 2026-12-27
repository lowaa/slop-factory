package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// withRepo configures h with one repo, app, for the debt log.
func withRepo(t *testing.T, h *harness) {
	t.Helper()
	repo := filepath.Join(h.home, "app")
	require.NoError(t, os.Mkdir(repo, 0o700))
	cfg := "user: ada\nharnesses: {claude-code: {}, pi: {}}\nrepos: [{name: app, path: " + repo + "}]\n"
	require.NoError(t, os.WriteFile(h.config, []byte(cfg), 0o600))
}

// A daemon's answers as `--json` prints them are what scripts parse, so
// they stay the same whatever carries them from the daemon: which fields
// are there, and an empty list as [] against null. The golden
// (testdata/json_output.golden) is rewritten with `go test ./internal/cli
// -run JSONOutputGolden -update`.
func TestJSONOutputGolden(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 11, 28, 12, 0, 0, 123456789, time.UTC)
	h.clock = clock.Func(func() time.Time { return at })
	withRepo(t, h)
	startDaemon(t, h)

	var b strings.Builder
	show := func(args ...string) {
		t.Helper()
		b.WriteString("$ slop-bot " + strings.Join(args, " ") + "\n" + h.ok(t, append(args, "--json")...) + "\n")
	}
	empty := [][]string{
		{"health"}, {"status"}, {"inbox"}, {"inbox", "--log"}, {"asks"}, {"discussions"}, {"autonomy"},
		{"concurrency", "show"}, {"harness", "default"}, {"worktrees"}, {"ticket", "list"}, {"debt", "list"},
		{"config", "reload"},
	}
	for _, args := range empty {
		show(args...)
	}
	show("autonomy", "on")
	show("concurrency", "set", "max_active=3")
	show("concurrency", "reset")
	show("cordon")
	show("cordon")
	show("health")
	show("uncordon")
	show("uncordon")
	show("debt", "add", "--repo", "app", "--where", "a.go:7:2", "--kind", "code", "tidy <this> & that")
	show("debt", "add", "--repo", "app", "--where", "a.go:7:2", "--kind", "code", "tidy <this> & that")
	show("ticket", "create", "--title", "first", "--body", "line one\nline two\t\u2028 é 🙂", "--status", "preparing", "--debt", "1")
	show("ticket", "create", "--title", "second", "--blocked-on", "1", "--auto-merge", "--background")
	show("ticket", "comment", "2", "noted")
	show("ticket", "set", "2", "--title", "renamed", "--auto-merge=false")
	show("ticket", "show", "1")
	show("ticket", "show", "2")
	show("ticket", "list")
	show("ticket", "refresh-reviews", "1")
	show("ticket", "unblock", "2", "--on", "1")
	show("ticket", "unblock", "2", "--on", "1")
	show("debt", "close", "1", "--reason", "gone")
	show("debt", "list", "--all")
	show("status")
	// A ticket's changes come to the event log by the ticket feed, after the
	// command that made them is answered.
	testwait.Until(t, "the last ticket change to be logged", func() bool {
		return strings.Contains(h.ok(t, "events"), `"type":"ticket.unblocked"`)
	})
	show("events")

	// Where the test runs, not what the daemon answers.
	out := strings.NewReplacer(h.home, "HOME", h.runtime, "RUNTIME",
		at.Local().Format(time.RFC3339Nano), at.Format(time.RFC3339Nano)).Replace(b.String())
	out = regexp.MustCompile(`"pid": \d+`).ReplaceAllString(out, `"pid": 1`)
	out = regexp.MustCompile(`"machine": "[0-9a-f]{32}"`).ReplaceAllString(out, `"machine": "MACHINE"`)
	golden(t, "json_output", out)
}

// health's times are the daemon's own clock's, in the machine's zone, in
// text and JSON alike.
func TestHealthShowsTheStartInLocalTime(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	at := time.Date(2026, 11, 28, 12, 0, 0, 5e8, time.Local)
	h.clock = clock.Func(func() time.Time { return at })
	startDaemon(t, h)
	assert.Contains(t, h.ok(t, "health"), " since 2026-11-28 12:00:00 on ")
	assert.Contains(t, h.ok(t, "health", "--json"), `"started_at": "`+at.Format(time.RFC3339Nano)+`"`)
}

// Text that isn't UTF-8 (a Latin-1 file pasted into a message, say) is
// delivered with each bad byte replaced: it is never a refusal, which would
// lose an agent's message, or block its tool call on a hook.
func TestTextThatIsntUTF8IsDeliveredNotRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	withRepo(t, h)
	startDaemon(t, h)
	h.ok(t, "debt", "add", "--repo", "app", "caf\xe9 \xff\xfe ok")
	assert.Contains(t, h.ok(t, "debt", "show", "1", "--json"), "caf\uFFFD \uFFFD\uFFFD ok")

	id := h.ticket(t, "ticket", "create", "--title", "t\xe9").ID
	require.NotEmpty(t, id)
	h.ok(t, "ticket", "set", id, "--title", "u\xe9")
	assert.Equal(t, "u\uFFFD", h.ticket(t, "ticket", "show", id).Title, "in a field a change may leave out, too")
}
