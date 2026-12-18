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
	body, err := ts[0].Ticket.Body()
	require.NoError(t, err)
	assert.Contains(t, body, "health")
	assert.True(t, ts[1].Ticket.Background)
	path := filepath.Join(dir, "brief")
	assert.Equal(t, path, ts[1].Ticket.BodyFile)
	require.ErrorContains(t, c.CheckFiles(), "body_file")
	_, err = ts[1].Ticket.Body()
	require.Error(t, err)
	require.NoError(t, os.WriteFile(path, []byte("Review"), 0o600))
	require.NoError(t, c.CheckFiles())
	body, err = ts[1].Ticket.Body()
	require.NoError(t, err)
	assert.Equal(t, "Review", body)
}

func TestInvalidTriggers(t *testing.T) {
	t.Parallel()
	valid := "{name: audit, when: {merged_prs: 1}, ticket: {template: audit}}"
	for rule, want := range map[string]string{
		valid + ", " + valid:                                       "listed twice",
		"{name: ../bad}":                                           ".name:",
		"{name: app, when: {merged_prs: -1}}":                      "positive merged_prs",
		"{name: app, when: {min_gap: -1s}}":                        "min_gap",
		"{name: app, ticket: {template: other}}":                   "choose template",
		"{name: app, ticket: {template: audit, body_file: brief}}": "choose template",
		"{name: app, ticket: {body_file: brief}}":                  "ticket.title",
	} {
		_, err := parse(t, fmt.Sprintf("repos: [{name: repo, path: src, triggers: [%s]}]\n", rule))
		require.ErrorContains(t, err, want)
	}
}
