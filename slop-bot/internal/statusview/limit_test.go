package statusview_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

func TestLimitWaitShowsLastReset(t *testing.T) {
	t.Parallel()
	until := now.Add(time.Hour)
	st := &api.Status{Agents: []api.AgentStatus{{State: "limit_wait", Harness: "codex"}}, Limits: []api.HarnessLimit{
		{Harness: "codex", Held: true, LapsesAt: until},
		{Harness: "codex", Held: true, LapsesAt: now.Add(time.Minute)},
		{Harness: "other", Held: true, LapsesAt: until.Add(time.Hour)},
		{Harness: "codex", LapsesAt: until.Add(time.Hour)},
	}}
	assert.Equal(t, "plan limit until "+until.Local().Format("Jan 2 15:04"), statusview.Rows(st, now)[0][4])
	assert.Equal(t, "plan reset, waiting for slot", statusview.Rows(st, until)[0][4])
}
