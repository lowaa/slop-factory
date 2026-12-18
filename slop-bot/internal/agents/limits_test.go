package agents_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// reportLimit has a fresh ticket's agent report used% of its plan, resetting
// at resets, then ask the user, so it waits without holding a slot (or
// stalling when the clock moves).
func (f *fixture) reportLimit(used float64, resets time.Time) *state.Agent {
	f.t.Helper()
	return f.reportLimits(fake.Command{Cmd: fake.CmdLimit, Used: used, ResetsAt: resets.Unix()})
}

// reportLimits is reportLimit for any limit commands.
func (f *fixture) reportLimits(limits ...fake.Command) *state.Agent {
	f.t.Helper()
	tk := f.file("reporter", nil)
	s := f.session()
	f.user(s)
	a := f.agentFor(tk.ID)
	f.turn(s, func() {
		f.do(s, limits...)
		_, err := f.mgr.Ask(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "?", nil, "")
		require.NoError(f.t, err)
	})
	f.await(agents.EventState, toState(state.StateWaitingUser))
	return a
}

// blockUntil waits for n timers on the fake clock, within the test's
// deadline.
func (f *fixture) blockUntil(n int) {
	f.t.Helper()
	done := make(chan struct{})
	go func() {
		f.clock.BlockUntil(n)
		close(done)
	}()
	select {
	case <-done:
	case <-f.ctx().Done():
		require.FailNow(f.t, "timers never set", "want %d, have %d", n, f.clock.Waiters())
	}
}

func heldFor(id ident.TicketID) func(*state.Event) bool {
	return func(e *state.Event) bool { return e.Ticket == id }
}

func TestAHarnessAtItsLimitHoldsNewAgentsUntilItsWindowResets(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	resets := t0.Add(time.Hour)
	f.reportLimit(97, resets)
	assert.Equal(t, []agents.HarnessLimit{{
		Harness: "claude-code", UsedPercent: 97, ResetsAt: resets, ReportedAt: t0, LapsesAt: resets, Threshold: config.DefaultLimitThreshold, Held: true,
	}}, f.mgr.Limits())

	// The reporter is quiet, so its timers are settled.
	timers := f.clock.Waiters()
	held := f.file("waits", nil)
	f.await(agents.EventHeld, heldFor(held.ID))
	f.await(agents.EventUserTold, nil)
	_, err := f.state.Agents.LiveForTicket(context.Background(), held.ID)
	require.ErrorIs(t, err, state.ErrNotFound, "held, not started")

	// The window resets on the clock, and the scheduler looks again by
	// itself: it set a timer for the reset.
	f.blockUntil(timers + 1)
	f.clock.Advance(time.Hour)
	f.await(agents.EventSpawned, heldFor(held.ID))
	assert.False(t, f.mgr.Limits()[0].Held)
}

// Each window is its own limit: the 5-hour one resetting doesn't free a
// plan whose weekly one is still full, and a report of one window doesn't
// replace another's.
func TestEveryFullWindowHoldsUntilTheLastResets(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	week := t0.Add(72 * time.Hour)
	f.reportLimits(
		fake.Command{Cmd: fake.CmdLimit, Window: "five_hour", Used: 99, ResetsAt: t0.Add(time.Hour).Unix()},
		fake.Command{Cmd: fake.CmdLimit, Window: "seven_day", Used: 96, ResetsAt: week.Unix()},
		fake.Command{Cmd: fake.CmdLimit, Window: "five_hour", Used: 98, ResetsAt: t0.Add(time.Hour).Unix()},
	)
	held := f.file("waits", nil)
	ev := f.await(agents.EventHeld, heldFor(held.ID))
	var p struct {
		Until time.Time `json:"until"`
	}
	require.NoError(t, json.Unmarshal(ev.Payload, &p))
	assert.Equal(t, week, p.Until)
	var windows []string
	for _, l := range f.mgr.Limits() {
		windows = append(windows, l.Window)
		assert.True(t, l.Held, l.Window)
	}
	assert.Equal(t, []string{"five_hour", "seven_day"}, windows)
}

// A full window with no reset time can't hold for ever: no agent is left
// on the harness to report it lower.
func TestAHoldWithNoResetTimeEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	f.reportLimits(fake.Command{Cmd: fake.CmdLimit, Used: 100})
	assert.Equal(t, t0.Add(agents.NoResetHold), f.mgr.Limits()[0].LapsesAt, "status calls it stale when the hold ends")
	timers := f.clock.Waiters()
	held := f.file("waits", nil)
	f.await(agents.EventHeld, heldFor(held.ID))
	f.blockUntil(timers + 1)
	f.clock.Advance(agents.NoResetHold)
	f.await(agents.EventSpawned, heldFor(held.ID))
}

func TestALowerReportReleasesTheHold(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "harnesses: {claude-code: {limit_threshold: 80}}\n")
	tk := f.file("reporter", nil)
	s := f.session()
	f.user(s)
	a := f.agentFor(tk.ID)
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdLimit, Used: 85})
	f.await(string(api.EventLimit), nil)
	held := f.file("waits", nil)
	f.await(agents.EventHeld, heldFor(held.ID))

	// 85% is past this harness's 80, with no reset time: held until the
	// harness says otherwise.
	f.do(s, fake.Command{Cmd: fake.CmdLimit, Used: 20})
	f.await(agents.EventSpawned, heldFor(held.ID))
	_ = a
}

func TestOnlyABlankUnstartedTicketFallsBackToAnotherHarness(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {}, codex: {}}\n", []string{"claude-code", "codex"})
	f.reportLimit(99, t0.Add(time.Hour))
	ctx := context.Background()

	blank := f.file("blank", nil)
	ev := f.await(agents.EventSpawned, heldFor(blank.ID))
	var p map[string]string
	require.NoError(t, json.Unmarshal(ev.Payload, &p))
	assert.Equal(t, "codex", p["harness"])
	assert.Equal(t, "codex", f.agentFor(blank.ID).Harness)
	f.session()

	named := f.file("named", func(nt *tickets.NewTicket) { nt.Agent.Harness = "claude-code" })
	f.await(agents.EventHeld, heldFor(named.ID))
	withModel := f.file("model", func(nt *tickets.NewTicket) { nt.Agent.Model = "claude-opus-5-5" })
	f.await(agents.EventHeld, heldFor(withModel.ID))
	withEffort := f.file("effort", func(nt *tickets.NewTicket) { nt.Agent.Effort = "max" })
	f.await(agents.EventHeld, heldFor(withEffort.ID))

	// A ticket that has had an agent keeps to its harness: the
	// conversation is there.
	started := f.file("started", func(nt *tickets.NewTicket) { nt.Assignee = "" })
	_, err := f.state.Agents.Create(ctx, &state.NewAgent{ID: "old", Ticket: started.ID, Harness: "claude-code", Driver: "rpc",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken("old")})
	require.NoError(t, err)
	// Done, not released: a released ticket is a person's, and isn't scheduled.
	_, err = f.state.Agents.SetState(ctx, &state.Transition{Agent: "old", To: state.StateDone})
	require.NoError(t, err)
	_, err = f.tickets.Assign(ctx, ident.UserPrincipal(), started.ID, "ada")
	require.NoError(t, err)
	f.mgr.Kick()
	f.await(agents.EventHeld, heldFor(started.ID))
}

// A blank ticket's model is its harness's configured one, so falling back
// takes the new harness's model, not the held one's: Claude's model name
// means nothing to Codex.
func TestAFallbackTakesTheNewHarnesssModel(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ cfg, want string }{
		"its configured model": {"harnesses: {claude-code: {model: claude-opus-5-5}, codex: {model: gpt-9}}\n", "gpt-9"},
		"its own default":      {"harnesses: {claude-code: {model: claude-opus-5-5}, codex: {}}\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixtureFor(t, tc.cfg, []string{"claude-code", "codex"})
			f.reportLimit(99, t0.Add(time.Hour))
			blank := f.file("blank", nil)
			f.await(agents.EventSpawned, heldFor(blank.ID))
			a := f.agentFor(blank.ID)
			assert.Equal(t, "codex", a.Harness)
			assert.Equal(t, tc.want, a.Model)
		})
	}
}

func TestARestartedDaemonStillHoldsAHarnessAtItsLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	require.NoError(t, f.mgr.Stop(context.Background()))
	require.NoError(t, f.state.Settings.SetHarnessLimit(context.Background(),
		&state.HarnessLimit{Harness: "claude-code", UsedPercent: 100, ResetsAt: t0.Add(time.Hour), ReportedAt: t0}))
	f.mgr = f.newManager(&fakeHarness{h: &fake.Harness{}})
	require.NoError(t, f.mgr.Start(context.Background()))
	stopInCleanup(t, func() *agents.Manager { return f.mgr })
	held := f.file("waits", nil)
	f.await(agents.EventHeld, heldFor(held.ID))
}

// Limits is listed by harness, then window, whatever order they were
// reported in, so what a reader sees doesn't shuffle between calls.
func TestLimitsAreListedByHarnessThenWindow(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, "harnesses: {claude-code: {}, codex: {}}\n", []string{"claude-code", "codex"})
	require.NoError(t, f.mgr.Stop(context.Background()))
	for _, l := range []state.HarnessLimit{
		{Harness: "codex", Window: "weekly"},
		{Harness: "codex", Window: "five_hour"},
		{Harness: "claude-code", Window: "seven_day"},
		{Harness: "claude-code", Window: "five_hour"},
		{Harness: "codex", Window: "daily"},
	} {
		require.NoError(t, f.state.Settings.SetHarnessLimit(context.Background(), &l))
	}
	f.mgr = f.newManager(&fakeHarness{h: &fake.Harness{}})
	require.NoError(t, f.mgr.Start(context.Background()))
	stopInCleanup(t, func() *agents.Manager { return f.mgr })

	var got []string
	for _, l := range f.mgr.Limits() {
		got = append(got, l.Harness+"/"+l.Window)
	}
	assert.Equal(t, []string{
		"claude-code" + "/five_hour", "claude-code" + "/seven_day",
		"codex" + "/daily", "codex" + "/five_hour", "codex" + "/weekly",
	}, got)
}

func TestAnEndedAgentsTranscriptIsRetained(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	a := f.agentFor(tk.ID)
	f.turn(s, func() {
		f.do(s, fake.Command{Cmd: fake.CmdToolStart, Tool: "shell", Text: "make"}, fake.Command{Cmd: fake.CmdToolEnd, Tool: "shell", Text: "ok"})
		require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "built"))
	})
	f.await(agents.EventRetained, func(e *state.Event) bool { return e.Agent == a.ID })
	f.await(agents.EventFinished, nil)

	kept, err := f.archive.Load(context.Background(), a.ID)
	require.NoError(t, err)
	var kinds []transcript.Kind
	for _, e := range kept {
		kinds = append(kinds, e.Kind)
	}
	assert.Equal(t, []transcript.Kind{transcript.User, transcript.ToolCall, transcript.ToolResult}, kinds)
	idx, err := f.state.Transcripts.ForAgent(context.Background(), a.ID)
	require.NoError(t, err)
	require.Len(t, idx, 1)
	assert.Equal(t, tk.ID, idx[0].Ticket)
	assert.Equal(t, t0.Add(f.cfg.Retention.Transcripts.D()), idx[0].RetainUntil)
	_, err = os.Stat(filepath.Join(f.paths.TranscriptsDir(), string(a.ID)+".jsonl"))
	require.NoError(t, err)
}

// A conversation whose transcript can't be found is told, not recorded as
// kept.
func TestAMissingTranscriptIsToldNotRetained(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "")
	tk := f.file("t", nil)
	s := f.session()
	f.user(s)
	a := f.agentFor(tk.ID)
	require.NoError(t, os.Remove(filepath.Join(f.transcripts, s.ID+".jsonl")))
	f.turn(s, func() {
		require.NoError(t, f.mgr.Done(f.ctx(), ident.AgentPrincipal(a.ID, tk.ID), "built"))
	})
	ev := f.await(agents.EventUserTold, func(e *state.Event) bool { return e.Agent == a.ID })
	assert.Contains(t, payloadOf[api.UserToldPayload](t, ev).Body, "transcript couldn't be kept")
	f.await(agents.EventFinished, nil)
	idx, err := f.state.Transcripts.ForAgent(context.Background(), a.ID)
	require.NoError(t, err)
	assert.Empty(t, idx)
}

func (f *fixture) failAtLimit(s *fake.Session, a ident.Principal, reset time.Time) {
	f.t.Helper()
	cmd := fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "failed", Cause: "limit", Window: "turn"}
	if !reset.IsZero() {
		cmd.ResetsAt = reset.Unix()
	}
	f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, cmd)
	e := f.await(agents.EventState, func(e *state.Event) bool {
		return e.Agent == a.Agent && (toState(state.StateIdle)(e) || toState(state.StateStalled)(e))
	})
	require.True(f.t, toState(state.StateIdle)(e), string(e.Payload))
	rec := f.agentFor(a.Ticket)
	require.True(f.t, rec.LimitWait)
	assert.Zero(f.t, rec.Nudges)
}

func TestLimitWaitResumesOldestWithinMaxActive(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoSlots)
	s1, _, a1 := f.startedAgent("second to fail", nil)
	s2, _, a2 := f.startedAgent("first to fail", nil)
	reset := t0.Add(2 * time.Minute)
	f.failAtLimit(s2, a2, reset)
	f.clock.Advance(time.Second)
	f.failAtLimit(s1, a1, reset)
	f.setLimits(map[string]int{config.KeyMaxActive: 1})
	held := f.file("new work", nil)
	f.await(agents.EventHeld, heldFor(held.ID))
	limits := f.mgr.Limits()
	require.Len(t, limits, 1)
	assert.True(t, limits[0].Held)
	assert.True(t, reset.Equal(limits[0].ResetsAt))
	f.tell(a1.Agent, "remember this")
	assert.Equal(t, 1, f.pending(a1.Agent))
	assert.Zero(t, f.mgr.PoolUsage()[0].Active)
	f.clock.Advance(reset.Sub(f.clock.Now()))
	first := f.awaitExcept(agents.EventDelivered, nil, ofType("", agents.EventSpawned))
	require.Equal(t, a2.Agent, first.Agent)
	assert.Contains(t, f.user(s2).Text, "plan limit")
	assert.Equal(t, 1, f.pending(a1.Agent))
	f.turn(s2, func() { f.ask(a2) })
	f.awaitExcept(agents.EventDelivered, of(a1.Agent), ofType("", agents.EventSpawned))
	got := f.user(s1).Text
	assert.Contains(t, got, "remember this")
	assert.Contains(t, got, "plan limit")
	f.turn(s1, func() { f.ask(a1) })
	f.await(agents.EventSpawned, heldFor(held.ID))
}

func TestLimitWaitSurvivesRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("wait", nil)
	f.failAtLimit(s, a, time.Time{})
	f.tell(a.Agent, "queued")
	f.restartWith(func() {})
	s = f.session()
	f.mgr.WaitStarts()
	require.True(t, f.agentFor(a.Ticket).LimitWait)
	assert.Equal(t, 1, f.pending(a.Agent))
	f.clock.Advance(agents.NoResetHold)
	got := f.user(s).Text
	assert.Contains(t, got, "plan limit")
	assert.Contains(t, got, "queued")
	f.turn(s, func() { f.ask(a) })
}

func TestOtherTurnFailuresStillStall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	for _, cause := range []string{"", "context_window"} {
		s, _, a := f.startedAgent("ordinary failure", nil)
		f.do(s, fake.Command{Cmd: fake.CmdTurnStart}, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "failed", Cause: cause})
		f.awaitExcept(agents.EventState, func(e *state.Event) bool { return e.Agent == a.Agent && toState(state.StateStalled)(e) },
			func(e *state.Event) bool {
				return e.Agent == a.Agent && string(e.Type) == agents.EventState && toState(state.StateIdle)(e)
			})
		assert.Empty(t, f.mgr.Limits())
	}
}

func TestLimitWaitDoesNotBlockAnotherHarness(t *testing.T) {
	t.Parallel()
	f := newFixtureFor(t, oneSlot+"harnesses: {claude-code: {}, codex: {}}\n", []string{"claude-code", "codex"})
	s, _, a := f.startedAgent("limited", nil)
	f.failAtLimit(s, a, t0.Add(time.Minute))
	other, _, b := f.startedAgent("other", nil)
	require.Equal(t, "codex", f.agentFor(b.Ticket).Harness)
	f.do(other, fake.Command{Cmd: fake.CmdTurnStart})
	f.clock.Advance(time.Minute)
	f.ask(b)
	f.do(other, fake.Command{Cmd: fake.CmdTurnEnd})
	assert.Contains(t, f.user(s).Text, "plan limit")
	f.turn(s, func() { f.ask(a) })
}

func TestASecondFailurePreservesAKnownReset(t *testing.T) {
	t.Parallel()
	f := newFixture(t, twoSlots)
	s1, _, a1 := f.startedAgent("known reset", nil)
	s2, _, a2 := f.startedAgent("unknown reset", nil)
	reset := t0.Add(time.Hour)
	f.failAtLimit(s1, a1, reset)
	f.failAtLimit(s2, a2, time.Time{})
	limits := f.mgr.Limits()
	require.Len(t, limits, 1)
	assert.True(t, reset.Equal(limits[0].ResetsAt), "%+v", limits)
}

func TestLimitWaitSurvivesHarnessRecovery(t *testing.T) {
	t.Parallel()
	f := newFixture(t, oneSlot)
	s, _, a := f.startedAgent("wait", nil)
	f.failAtLimit(s, a, t0.Add(time.Minute))
	f.do(s, fake.Command{Cmd: fake.CmdExit, Code: 3})
	resumed := f.session()
	f.await(agents.EventResumed, of(a.Agent))
	require.True(t, f.agentFor(a.Ticket).LimitWait)
	f.clock.Advance(time.Minute)
	assert.Contains(t, f.user(resumed).Text, "plan limit")
	f.turn(resumed, func() { f.ask(a) })
}
