package agents_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// A harness's warning (it may have changed under its driver) reaches the
// user's inbox, once per text a session: a driver may repeat one.
func TestAHarnessWarningIsToldToTheUserOncePerText(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	tk := f.file("warned", nil)
	s := f.session()
	f.user(s)
	f.turn(s, func() {
		f.do(s,
			fake.Command{Cmd: fake.CmdWarning, Text: "its footer changed"},
			fake.Command{Cmd: fake.CmdWarning, Text: "its footer changed"},
			fake.Command{Cmd: fake.CmdWarning, Text: "its version is untested"},
		)
	})
	a := f.agentFor(tk.ID)
	// The last warning's note comes after the others': one pump reads them.
	last := f.await(agents.EventUserTold, toldContaining("its version is untested"))
	assert.Equal(t, a.ID, last.Agent)
	assert.Contains(t, payloadOf[api.UserToldPayload](t, last).Body, "agent "+string(a.ID)+"'s "+a.Harness+" session warns: its version is untested")

	evs, err := f.state.Events.ReadAfter(context.Background(), 0, 500)
	require.NoError(t, err)
	footer, all := 0, 0
	for _, e := range evs {
		if string(e.Type) != agents.EventUserTold || e.Agent != a.ID {
			continue
		}
		all++
		if toldContaining("its footer changed")(&e) {
			footer++
		}
	}
	assert.Equal(t, 1, footer, "a repeated warning is told once")
	assert.Equal(t, 2, all, "only warnings are told")
}

// A warning that couldn't be queued for the user isn't counted as told:
// the next like it tries again.
func TestAWarningThatCouldntBeToldIsToldWhenItRepeats(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	tk := f.file("warned", nil)
	s := f.session()
	f.user(s)
	a := f.agentFor(tk.ID)
	f.failOn("BEFORE INSERT ON messages WHEN NEW.recipient = 'user'")
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdWarning, Text: "its footer changed"})
		// The pump logs the event after it has tried to tell the user.
		f.await(string(api.HarnessEvent("warning")), func(e *state.Event) bool { return e.Agent == a.ID })
		f.dropFailure()
		f.do(s, fake.Command{Cmd: fake.CmdWarning, Text: "its footer changed"})
	})
	f.await(agents.EventUserTold, toldContaining("its footer changed"))
	assert.Contains(t, f.logs.String(), "telling the user a harness's warning")
}
