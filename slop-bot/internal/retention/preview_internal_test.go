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

func TestScopeValidity(t *testing.T) {
	t.Parallel()
	// The most days that still fit a time.Duration.
	const maxDays = 106751
	for name, c := range map[string]struct {
		scope Scope
		valid bool
	}{
		"expired":            {Scope{Kind: Expired}, true},
		"expired with an ID": {Scope{Kind: Expired, ID: "1"}, false},
		"expired with days":  {Scope{Kind: Expired, Days: 1}, false},
		"age":                {Scope{Kind: Age, Days: 1}, true},
		"age at the limit":   {Scope{Kind: Age, Days: maxDays}, true},
		"age past the limit": {Scope{Kind: Age, Days: maxDays + 1}, false},
		"age without days":   {Scope{Kind: Age}, false},
		"age with an ID":     {Scope{Kind: Age, ID: "1", Days: 1}, false},
		"ticket":             {Scope{Kind: Ticket, ID: "7"}, true},
		"chat":               {Scope{Kind: Chat, ID: "7"}, true},
		"chat with days":     {Scope{Kind: Chat, ID: "7", Days: 1}, false},
		"zero ID":            {Scope{Kind: Ticket, ID: "0"}, false},
		"non canonical ID":   {Scope{Kind: Ticket, ID: "07"}, false},
		"unknown kind":       {Scope{Kind: "other"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.valid, c.scope.valid())
		})
	}
}
