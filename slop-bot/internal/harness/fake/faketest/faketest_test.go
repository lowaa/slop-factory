package faketest

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

func TestMain(m *testing.M) { Main(m) }

// Messages sent together arrive in whatever order the fake sends them, so
// the puppet's two ways to a report (from the session while looking for a
// later one, holding what it passes over, and from what it held) are taken
// here in an order the test fixes, not by the race the conformance suite has.
func TestAReportPassedOverIsHeldForTheCheckThatWantsIt(t *testing.T) {
	t.Parallel()
	for name, tui := range map[string]bool{"rpc": false, "tui": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctl := controller(t)
			ctx := testwait.Context(t, "the puppet's steps")
			conn, err := net.Dial("unix", ctl.Socket())
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			enc := json.NewEncoder(conn)
			require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepStarted, ID: "a1"}))
			p := &Puppet{ctl: ctl, tui: tui}
			_, _, err = p.Started(ctx)
			require.NoError(t, err)
			require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepUser, Text: "first"}))
			require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepUser, Text: "second"}))

			got, err := p.user(ctx, p.Session(), "second", nil)
			require.NoError(t, err)
			assert.Equal(t, "second", got.Text)
			got, err = p.user(ctx, p.Session(), "first", nil)
			require.NoError(t, err)
			assert.Equal(t, "first", got.Text, "the one passed over was held")
			assert.Empty(t, p.held)
		})
	}
}

func TestAStepThatFailsEndsTheWaitForAReport(t *testing.T) {
	t.Parallel()
	p := &Puppet{}
	stepErr := errors.New("no step")
	_, err := p.user(context.Background(), nil, "x", func() error { return stepErr })
	assert.ErrorIs(t, err, stepErr)
}

func TestReplyGivesUpWhenTheFakeEndsBeforeItsScript(t *testing.T) {
	t.Parallel()
	ctl := controller(t)
	ctx := testwait.Context(t, "the puppet's steps")
	conn, err := net.Dial("unix", ctl.Socket())
	require.NoError(t, err)
	enc := json.NewEncoder(conn)
	require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepStarted, ID: "gone"}))
	p := &Puppet{ctl: ctl}
	_, _, err = p.Started(ctx)
	require.NoError(t, err)

	require.NoError(t, p.Reply(ctx, "hi"))
	// The fake got the message, then died: no command of the script is acked.
	require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepUser, Text: "hi"}))
	require.NoError(t, conn.Close())

	p.scripts.Wait()
	assert.NoError(t, p.Received(ctx, "hi", false), "it consumed the message before giving up")
}

// A fake whose conversation let go of it (Close) is still running when the
// test ends: EndFakes has it exit on its own, as its coverage needs, not by
// the SIGHUP the server's kill would give it.
func TestEndFakesHasAFakeLetGoOfExitOnItsOwn(t *testing.T) {
	t.Parallel()
	rig := NewTUI(t, &TUIOptions{})
	ctx := testwait.Context(t, "the puppet's steps")
	conv, err := rig.Harness.Start(ctx, Workspace(t, "a1"), nil)
	require.NoError(t, err)
	_, _, err = rig.Puppet.Started(ctx)
	require.NoError(t, err)
	lasting, ok := conv.(harness.Lasting)
	require.True(t, ok)
	require.NoError(t, lasting.Close())

	EndFakes(t, rig.Ctl, rig.Host)
	st, err := rig.Host.Status(ctx, fake.SessionName("a1"))
	require.NoError(t, err)
	assert.True(t, st.Dead, "exited before the server is killed")
	assert.Equal(t, 0, st.ExitStatus, "its own exit, not a signal's")
}

// Consumers' tests start this binary as the fake with only what FakeEnv
// adds.
func TestFakeEnvMakesAChildTheFake(t *testing.T) {
	t.Parallel()
	bin, err := os.Executable()
	require.NoError(t, err)
	env := map[string]string{fake.EnvID: "child"}
	FakeEnv(env)
	cmd := exec.CommandContext(testwait.Context(t, "the child"), bin) // #nosec G204 -- this test binary
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdin = strings.NewReader(`{"op":"user","text":"hi"}` + "\n")
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Contains(t, string(out), `echo: hi`)
}

func TestThePuppetSaysWhatTheFakeGotInstead(t *testing.T) {
	t.Parallel()
	ctl := controller(t)
	ctx := testwait.Context(t, "the puppet's steps")
	conn, err := net.Dial("unix", ctl.Socket())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	enc := json.NewEncoder(conn)
	require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepStarted, ID: "a2"}))
	p := &Puppet{ctl: ctl}
	_, _, err = p.Started(ctx)
	require.NoError(t, err)
	require.ErrorContains(t, p.Remembers(ctx, ""), "not resumed")

	require.NoError(t, enc.Encode(fake.Report{Rep: fake.RepUser, Text: "hi", MidTurn: true}))
	require.ErrorContains(t, p.Received(ctx, "hi", false), `received "hi" (mid-turn true`)
}
