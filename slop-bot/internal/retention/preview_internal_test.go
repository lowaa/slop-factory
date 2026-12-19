package retention

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSharedObjectNeedsAllOwnersToExpire(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, pinned := range []bool{false, true} {
		p := &planner{preview: Preview{At: now}, groups: map[string]*Group{}, refs: map[string][]string{}}
		for _, id := range []string{"session:a", "session:b"} {
			g := &Group{ID: id}
			p.groups[id] = g
			g.window(now.Add(-24*time.Hour), 24*time.Hour)
			p.reference(id, "object:1")
		}
		if pinned {
			p.groups["session:b"].protect("pinned")
		}
		p.groups["object:1"] = &Group{ID: "object:1"}
		p.resolve()
		assert.True(t, p.groups["session:a"].Eligible)
		assert.Equal(t, !pinned, p.groups["object:1"].Eligible)
	}
}
