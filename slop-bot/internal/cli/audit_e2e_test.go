package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
)

// The trigger starts its hourly wait after saving the initial baseline.
type auditClock struct {
	clock.Real
	waiting chan chan time.Time
}

func (c *auditClock) After(d time.Duration) <-chan time.Time {
	if d != time.Hour {
		return c.Real.After(d)
	}
	tick := make(chan time.Time, 1)
	select {
	case c.waiting <- tick:
	default:
	}
	return tick
}

func TestAuditFilesLinkedPaydownsThroughTheCLI(t *testing.T) {
	t.Parallel()
	t.Run("missing report", func(t *testing.T) { runAudit(t, false, false) })
	t.Run("with report and autonomy enabled", func(t *testing.T) { runAudit(t, true, false) })
	t.Run("agent recording disabled", func(t *testing.T) { runAudit(t, true, true) })
}

func runAudit(t *testing.T, withReport, disabled bool) {
	t.Helper()
	git := gitxtest.New(t)
	remote, repo := t.TempDir(), t.TempDir()
	gitRepo(t, remote)
	if withReport {
		script := `#!/bin/sh
mkdir -p health-report
echo '1 duplicate pair in date.go and parse.go' >health-report/health.md
`
		require.NoError(t, os.WriteFile(filepath.Join(remote, "health.sh"), []byte(script), 0o700))
		_, err := git.Run(t.Context(), remote, "add", "health.sh")
		require.NoError(t, err)
		_, err = git.Run(t.Context(), remote, "commit", "-m", "add health report")
		require.NoError(t, err)
	}
	_, err := git.Run(t.Context(), repo, "clone", remote, ".")
	require.NoError(t, err)
	clk := &auditClock{waiting: make(chan chan time.Time, 3)}
	policy := ""
	if disabled {
		policy = "debt: {enabled: false}\n"
	}
	e := newE2EOn(t, policy+"user: ada\nharnesses: {claude-code: {}}\nrepos:\n - name: app\n   path: "+repo+`
   audit: {max_paydown_tickets: 1}
   triggers:
    - name: weekly
      when: {merged_prs: 1}
      ticket: {template: audit}
`, clk)
	// Retention, triggers and the review-link recheck each schedule an
	// hourly sweep.
	var ticks [3]chan time.Time
	for i := range ticks {
		select {
		case ticks[i] = <-clk.waiting:
		case <-e.ctx().Done():
			t.Fatal("initial sweeps did not finish")
		}
	}
	e.h.ok(t, "debt", "add", "--repo", "app", "--where", "date.go:3", "Duplicate date parsers drift on invalid input")
	_, err = git.Run(t.Context(), remote, "commit", "--allow-empty", "-m", "change (#7)")
	require.NoError(t, err)
	for _, tick := range ticks {
		tick <- clk.Now()
	}
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)
	kick, err := s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	for _, want := range []string{"Health audit for app", "1 open", "at most 1 paydown", "report is unavailable", "debt list --repo app", "ticket list", "outer tests"} {
		assert.Contains(t, kick.Text, want)
	}
	e.do(s, fake.CmdTurnStart)
	if withReport {
		e.h.ok(t, "autonomy", "on")
	}
	result, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: []string{"sh", "-c", `if test -f health.sh; then ./health.sh && cat health-report/health.md; else echo "No health.sh available"; fi`}})
	require.NoError(t, err)
	require.Zero(t, result.Code, result.Stderr)
	e.agent(s, "ticket", "list", "--json")
	e.agent(s, "debt", "list", "--repo", "app", "--open", "--json")
	if disabled {
		assert.NotContains(t, kick.Text, "debt add")
		assert.Contains(t, kick.Text, "only for existing debt items")
		assert.Equal(t, exitNoPerm, e.agentRun(s, "debt", "add", "--repo", "app", "Unused retry helper").Code)
		e.h.ok(t, "debt", "add", "--repo", "app", "Unused retry helper")
	} else {
		assert.Contains(t, kick.Text, "debt add --repo app")
		duplicate := e.agent(s, "debt", "add", "--repo", "app", "--where", "date.go:42", "Duplicate date parsers drift on invalid input")
		assert.Contains(t, duplicate.Stdout, "item 1 already")
		e.agent(s, "debt", "add", "--repo", "app", "Unused retry helper")
	}
	unlinked := e.agentRun(s, "ticket", "create", "--title", "unlinked")
	assert.Contains(t, unlinked.Stderr, "requires --debt")
	create := []string{"ticket", "create", "--repo", "app", "--title", "Merge the date parsers", "--body", "date.go and parse.go diverge on invalid input. Preserve TestParse behaviour.", "--json", "--debt", "1"}
	var child api.Ticket
	require.NoError(t, json.Unmarshal([]byte(e.agent(s, create...).Stdout), &child))
	require.NotEmpty(t, child.Parent)
	assert.Empty(t, child.Assignee)
	assert.True(t, child.Background)
	assert.Equal(t, "agent", child.CreatedBy.Kind)
	assert.Contains(t, e.agentRun(s, create...).Stderr, "already being paid down")
	over := e.agentRun(s, "ticket", "create", "--title", "Remove retry helper", "--debt", "2")
	assert.NotZero(t, over.Code)
	assert.Contains(t, over.Stderr, "limit of 1 paydown")
	assert.Empty(t, e.h.debt(t, "debt", "show", "2").Paydown)
	report := strings.TrimSpace(result.Stdout)
	if withReport {
		require.Equal(t, "1 duplicate pair in date.go and parse.go", report)
	} else {
		require.Equal(t, "No health.sh available", report)
	}
	e.agent(s, "ticket", "comment", child.Parent, report)
	audit := e.h.ticket(t, "ticket", "show", child.Parent)
	require.NotEmpty(t, audit.Comments)
	assert.Equal(t, report, audit.Comments[0].Body)
	assert.Equal(t, child.ID, e.h.debt(t, "debt", "show", "1").Paydown)
	e.h.ok(t, "ticket", "assign", child.ID, "me")
	assigned := e.h.ticket(t, "ticket", "show", child.ID)
	assert.True(t, assigned.Background)
	assert.Equal(t, "ada", assigned.Assignee)
	require.Len(t, assigned.Debt, 1)
	assert.Equal(t, int64(1), assigned.Debt[0].ID)
}
