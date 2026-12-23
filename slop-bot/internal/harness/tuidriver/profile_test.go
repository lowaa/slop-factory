package tuidriver

import (
	"context"
	"errors"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"testing"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestARenderedPasteIsANewOccurrence(t *testing.T) {
	t.Parallel()
	p := &Profile{}
	const ptr = "1 new message: run `slop-bot inbox`"
	assert.True(t, p.rendered("> ", "> 1 new message: run\n`slop-bot inbox`", ptr), "wrapped across lines")
	assert.False(t, p.rendered("> "+ptr+"\n> ", "> "+ptr+"\n> ", ptr), "an earlier delivery still on screen is not this paste")
	assert.True(t, p.rendered("> "+ptr+"\n> ", "> "+ptr+"\n> "+ptr, ptr))
}

// refuser refuses every call but the allowed command.
type refuser struct{ allowed string }

func (g refuser) Check(_ context.Context, by ident.Principal, call *harness.Call) *harness.ToolVerdict {
	return &harness.ToolVerdict{Allow: call.Command == g.allowed, Reason: "no " + call.Command + " for " + by.String()}
}

// With no daemon to ask, a hook gets the default reply, but for a tool call
// the gate refuses.
func TestOfflineStillRefusesWhatTheGateDoes(t *testing.T) {
	t.Parallel()
	p := &Profile{
		Harness: "x",
		ParseHook: func(event string, payload []byte) (*HookCall, error) {
			switch event {
			case "tool":
				return &HookCall{Tool: &harness.Call{Kind: harness.CallShell, Command: string(payload)}}, nil
			case "bad":
				return nil, errors.New("unreadable")
			}
			return &HookCall{}, nil
		},
		Default: func(event string) []byte { return []byte("default " + event) },
		Deny:    func(reason string) []byte { return []byte("denied: " + reason) },
	}
	gate := refuser{allowed: "ls"}
	for _, tc := range []struct{ event, payload, want string }{
		{"tool", "ls", "default tool"},
		{"tool", "merge", "denied: no merge for " + ident.Principal{}.String()},
		{"bad", "merge", "default bad"},
		{"stop", "", "default stop"},
	} {
		got, err := p.Offline(t.Context(), tc.event, []byte(tc.payload), gate)
		require.NoError(t, err)
		assert.Equal(t, tc.want, string(got), "%s %s", tc.event, tc.payload)
	}
	got, err := p.Offline(t.Context(), "tool", []byte("merge"), nil)
	require.NoError(t, err)
	assert.Equal(t, "default tool", string(got), "no gate")

	_, err = (&Profile{Harness: "x"}).Offline(t.Context(), "tool", nil, gate)
	assert.ErrorContains(t, err, "x's profile has no offline reply")
}

func TestAProfileMaySayWhenAPasteIsRendered(t *testing.T) {
	t.Parallel()
	p := &Profile{Rendered: func(before, after, text string) bool { return before == "b" && after == "a" && text == "t" }}
	assert.True(t, p.rendered("b", "a", "t"))
	assert.False(t, p.rendered("b", "b", "t"))
}
