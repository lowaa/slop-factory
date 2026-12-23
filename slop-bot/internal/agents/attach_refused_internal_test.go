package agents

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lowaa/go-statechart/chartactor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/agentfsm"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// Each refusal the machine gives an attach is the error the API has always
// given for it: callers (the CLI, the daemon's routes) match on these.
func TestAnAttachTheMachineRefusesSaysWhyAsTheAPIDoes(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	r := idleAgent("a1", t0Park)
	r.status.Store(&agentfsm.Status{Holder: "other-cli"})
	rec := &state.Agent{ID: "a1", Harness: "claude-code"}
	for name, c := range map[string]struct {
		err  error
		want error
	}{
		"already attached": {err: agentfsm.ErrAlreadyAttached, want: state.ErrConflict},
		"parked":           {err: agentfsm.ErrParked, want: ErrNoLiveAgent},
		"finishing":        {err: agentfsm.ErrFinishing, want: ErrNoLiveAgent},
		"stopping":         {err: agentfsm.ErrStopping, want: ErrStopping},
		"no hand-over":     {err: agentfsm.ErrNoHandOver, want: ErrNoHandOver},
		"not live":         {err: agentfsm.ErrNotLive, want: ErrNoLiveAgent},
		"actor closed":     {err: chartactor.ErrClosed, want: ErrNoLiveAgent},
		"caller gone":      {err: fmt.Errorf("%w: %w", chartactor.ErrWithdrawn, context.Canceled), want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.ErrorIs(t, m.attachRefused(r, rec, c.err), c.want)
		})
	}

	var held *state.LeaseHeldError
	require.ErrorAs(t, m.attachRefused(r, rec, agentfsm.ErrAttachPending), &held)
	assert.Equal(t, "other-cli", held.Holder, "a second attach is told who is attaching")
}

// planConv is a conversation with an attach plan.
type planConv struct {
	harness.Conversation
	plan *harness.AttachPlan
	err  error
}

func (c *planConv) AttachPlan(context.Context) (*harness.AttachPlan, error) { return c.plan, c.err }

func TestBrowserSelectionCannotFollowAMoveOrWakeAGoneWorker(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	m.slots.do(func(p *pool) { track(p, a) })
	a.setSession(nil)
	unavailable, err := m.Terminal(t.Context(), a.id)
	require.NoError(t, err)
	assert.Empty(t, unavailable.Mode)

	cmd := &harness.LaunchSpec{Path: "tui"}
	plan := &harness.AttachPlan{Kind: harness.Join, Command: cmd, Display: cmd,
		Input: func(context.Context, []byte) error { return nil }}
	a.setSession(&session{
		conv: &planConv{plan: plan}, exited: make(chan struct{}),
		caps: harness.Capabilities{Joinable: true, OutlivesDaemon: true},
	})
	target, err := m.Terminal(t.Context(), a.id)
	require.NoError(t, err)
	require.Equal(t, "join", target.Mode)
	req := &AttachRequest{Terminal: target, Holder: "browser"}
	a.move.Lock()
	_, err = m.Attach(t.Context(), req)
	a.move.Unlock()
	require.ErrorIs(t, err, ErrNoLiveAgent)
	assert.ErrorContains(t, err, "moving")

	m.slots.forget(a.id)
	_, err = m.Attach(t.Context(), req)
	require.ErrorIs(t, err, ErrNoLiveAgent)
	assert.Nil(t, leaseOf(t, a))
}

func TestBrowserRefusesCLIOnlyPlans(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	r := idleAgent("a1", t0Park)
	a := &state.Agent{ID: "a1"}
	cmd := &harness.LaunchSpec{Path: "tui"}
	for _, plan := range []*harness.AttachPlan{
		{Kind: harness.Join, Command: cmd},
		{Kind: harness.Join, Command: cmd, Display: cmd},
		{Kind: harness.HandOver, Command: cmd},
	} {
		s := &session{
			conv: &planConv{plan: plan}, exited: make(chan struct{}),
			caps: harness.Capabilities{Joinable: true, OutlivesDaemon: true},
		}
		r.setSession(s)
		_, err := m.attachPlan(t.Context(), r, a, &AttachRequest{})
		require.NoError(t, err)
		req := &AttachRequest{Terminal: &Terminal{exited: s.exited}}
		_, err = m.attachPlan(t.Context(), r, a, req)
		require.ErrorIs(t, err, ErrNoHandOver)
	}
}

// What a conversation says of how to hand it over decides the attach's
// plan, or refuses it before the machine is asked.
func TestAnAttachPlanIsWhatTheConversationSays(t *testing.T) {
	t.Parallel()
	m := bareManager(t, 4)
	spec := &harness.LaunchSpec{Args: []string{"tui"}}
	joinable := harness.Capabilities{Joinable: true, OutlivesDaemon: true}
	rec := &state.Agent{ID: "a1", Harness: "pi"}
	for name, c := range map[string]struct {
		conv     *planConv
		caps     harness.Capabilities
		noResume bool
		want     agentfsm.Plan
		refused  bool
	}{
		"a hand-over":           {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.HandOver, Command: spec}}, want: agentfsm.PlanHandOver},
		"a join":                {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.Join, Command: spec}}, caps: joinable, want: agentfsm.PlanJoin},
		"a join released":       {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.Join, Command: spec}}, caps: joinable, noResume: true, refused: true},
		"a session that ends":   {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.Join, Command: spec}}, refused: true},
		"a join only for now":   {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.Join, Command: spec}}, caps: harness.Capabilities{Joinable: true}, refused: true},
		"it lasts, unjoinable":  {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.Join, Command: spec}}, caps: harness.Capabilities{OutlivesDaemon: true}, refused: true},
		"no TUI":                {conv: &planConv{plan: &harness.AttachPlan{Kind: harness.HandOver}}, refused: true},
		"the plan can't be had": {conv: &planConv{err: errors.New("no tmux")}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := idleAgent("a1", t0Park)
			r.setSession(&session{conv: c.conv, caps: c.caps, exited: make(chan struct{})})
			plan, err := m.attachPlan(context.Background(), r, rec, &AttachRequest{NoResume: c.noResume})
			if c.refused {
				require.ErrorIs(t, err, ErrNoHandOver)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, plan.kind)
			assert.Same(t, spec, plan.spec)
		})
	}

	r := idleAgent("a2", t0Park)
	r.setSession(nil)
	plan, err := m.attachPlan(context.Background(), r, rec, &AttachRequest{})
	require.NoError(t, err)
	assert.Equal(t, agentfsm.PlanNone, plan.kind, "nothing running: the machine says why")
}
