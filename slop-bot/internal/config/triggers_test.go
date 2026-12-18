package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoTriggerSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c, err := Parse([]byte(`
repos:
 - name: app
   path: src
   triggers:
    - name: weekly
      when: {merged_prs: 15, changed_lines: 5000, min_gap: 168h}
      ticket: {template: audit}
    - name: report
      when: {changed_lines: 30}
      ticket: {title: Report, body_file: brief, background: true}
concurrency: {background: {max_weekly_usage: 72.5}}
`), dir, dir)
	require.NoError(t, err)
	require.Len(t, c.Repos[0].Triggers, 2)
	ts := c.Repos[0].Triggers
	assert.Equal(t, 168*time.Hour, ts[0].When.MinGap.D())
	assert.Equal(t, 15, ts[0].When.MergedPRs)
	assert.Equal(t, 5000, ts[0].When.ChangedLines)
	assert.InDelta(t, 72.5, c.Concurrency.Background.MaxWeeklyUsage, 0)
	body, err := ts[0].Ticket.Body(&AuditData{})
	require.NoError(t, err)
	assert.Contains(t, body, "health")
	assert.True(t, ts[1].Ticket.Background)
	path := filepath.Join(dir, "brief")
	assert.Equal(t, path, ts[1].Ticket.BodyFile)
	require.ErrorContains(t, c.CheckFiles(), "body_file")
	_, err = ts[1].Ticket.Body(&AuditData{})
	require.Error(t, err)
	require.NoError(t, os.WriteFile(path, []byte("Review"), 0o600))
	require.NoError(t, c.CheckFiles())
	body, err = ts[1].Ticket.Body(&AuditData{})
	require.NoError(t, err)
	assert.Equal(t, "Review", body)
}

func TestInvalidTriggers(t *testing.T) {
	t.Parallel()
	valid := "{name: audit, when: {merged_prs: 1}, ticket: {template: audit}}"
	for rule, want := range map[string]string{
		valid + ", " + valid:                      "listed twice",
		"{name: ../bad}":                          ".name:",
		"{name: app, when: {merged_prs: -1}}":     "positive merged_prs",
		"{name: app, when: {min_gap: -1s}}":       "min_gap",
		"{name: app, ticket: {template: other}}":  "choose template",
		"{name: app, ticket: {body_file: brief}}": "ticket.title",
	} {
		_, err := parse(t, fmt.Sprintf("repos: [{name: repo, path: src, triggers: [%s]}]\n", rule))
		require.ErrorContains(t, err, want)
	}
}

func TestAuditTemplateOverrideAndLimits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := func(n int) (*Config, error) {
		return Parse([]byte(fmt.Sprintf(`repos:
 - name: app
   path: src
   audit: {max_paydown_tickets: %d}
   triggers:
    - name: weekly
      when: {merged_prs: 1}
      ticket: {template: audit, body_file: brief}
`, n)), dir, dir)
	}
	_, err := cfg(-1)
	require.ErrorContains(t, err, "max_paydown_tickets")
	c, err := cfg(0)
	require.NoError(t, err)
	r := &c.Repos[0]
	assert.Zero(t, r.Audit.Limit())
	var defaults Audit
	assert.Equal(t, 5, defaults.Limit())
	path := filepath.Join(dir, "brief")
	for _, bad := range []string{"{{", "{{.Typo}}", "  "} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0o600))
		require.ErrorContains(t, c.CheckFiles(), "body_file")
		_, err = c.Reload(c)
		require.ErrorIs(t, err, ErrInvalidReload)
	}
	require.NoError(t, os.WriteFile(path, []byte("Check {{.Repo}} {{.Base}}..{{.Head}}, {{.OpenDebt}} debts, cap {{.MaxPaydownTickets}}"), 0o600))
	require.NoError(t, c.CheckFiles())
	ticket := r.Triggers[0].Ticket
	data := &AuditData{Repo: r.Name, Base: "first", Head: "last", OpenDebt: 2, MaxPaydownTickets: r.Audit.Limit()}
	body, err := ticket.Body(data)
	require.NoError(t, err)
	assert.Equal(t, "Check app first..last, 2 debts, cap 0", body)
	ticket.Template = ""
	body, err = ticket.Body(data)
	require.NoError(t, err)
	assert.Contains(t, body, "{{.Repo}}", "generic tickets stay literal")
}
