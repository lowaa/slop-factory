package state_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// agentContext is the part of an agent's row a Transition's optional fields
// write.
type agentContext struct {
	Declared, Summary string
	HoldsSlot         bool
}

func (f *fixture) context(t *testing.T, id ident.AgentID) agentContext {
	t.Helper()
	a, err := f.Agents.Get(context.Background(), id)
	require.NoError(t, err)
	return agentContext{Declared: a.Declared, Summary: a.DeclaredSummary, HoldsSlot: a.HoldsSlot}
}

var seeded = agentContext{Declared: "done", Summary: "shipped", HoldsSlot: true}

// newAttached is an agent attached with seeded as its context, one minute
// after t0.
func newAttached(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.createAgent(t, "a1", "1")
	f.clock.Advance(time.Minute)
	changed, err := f.Agents.SetState(context.Background(), &state.Transition{
		Agent: "a1", To: state.StateAttached, Reason: "attached",
		Declared: ptr(seeded.Declared), DeclaredSummary: ptr(seeded.Summary), HoldsSlot: ptr(seeded.HoldsSlot),
	})
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, seeded, f.context(t, "a1"))
	return f
}

// A field the transition sets overwrites the stored one, even with its zero
// value; one it leaves nil keeps the stored one. The move is recorded as any
// other.
func TestSetStateWritesTheContextItSetsWithTheMove(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(*state.Transition)
		want agentContext
	}{
		{
			name: "none set, as every existing caller",
			set:  func(*state.Transition) {},
			want: seeded,
		},
		{
			name: "one set",
			set:  func(tr *state.Transition) { tr.DeclaredSummary = ptr("rewritten") },
			want: agentContext{Declared: "done", Summary: "rewritten", HoldsSlot: true},
		},
		{
			name: "zero values set clear",
			set: func(tr *state.Transition) {
				tr.Declared, tr.HoldsSlot = ptr(""), ptr(false)
			},
			want: agentContext{Summary: "shipped"},
		},
		{
			name: "all set",
			set: func(tr *state.Transition) {
				tr.Declared, tr.DeclaredSummary, tr.HoldsSlot = ptr("ask"), ptr("which?"), ptr(false)
			},
			want: agentContext{Declared: "ask", Summary: "which?"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAttached(t)
			ctx := context.Background()
			f.clock.Advance(time.Minute)
			tr := &state.Transition{Agent: "a1", To: state.StateWorking, Reason: "handed back"}
			tc.set(tr)

			changed, err := f.Agents.SetState(ctx, tr)
			require.NoError(t, err)
			assert.True(t, changed)

			assert.Equal(t, tc.want, f.context(t, "a1"))
			got, err := f.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			assert.Equal(t, state.StateWorking, got.State)
			assert.Equal(t, t0.Add(2*time.Minute), got.StateSince)
			hist, err := f.Agents.History(ctx, "a1")
			require.NoError(t, err)
			require.Len(t, hist, 3, "created, attached, and this move")
			last := hist[2]
			assert.Equal(t, state.StateAttached, last.From)
			assert.Equal(t, state.StateWorking, last.To)
			assert.Equal(t, "handed back", last.Reason)
			assert.Equal(t, t0.Add(2*time.Minute), last.At)
		})
	}
}

// An agent already in To has its context written, and nothing else: no
// history row, no event, and StateSince still says since when. Any one field
// set alone is written: the commit hook writes on a change to any of them.
func TestSetStateToTheSameStateWritesOnlyTheContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		set  func(*state.Transition)
		want agentContext
	}{
		{
			name: "Declared alone",
			set:  func(tr *state.Transition) { tr.Declared = ptr("ask") },
			want: agentContext{Declared: "ask", Summary: "shipped", HoldsSlot: true},
		},
		{
			name: "DeclaredSummary alone",
			set:  func(tr *state.Transition) { tr.DeclaredSummary = ptr("rewritten") },
			want: agentContext{Declared: "done", Summary: "rewritten", HoldsSlot: true},
		},
		{
			name: "HoldsSlot alone",
			set:  func(tr *state.Transition) { tr.HoldsSlot = ptr(false) },
			want: agentContext{Declared: "done", Summary: "shipped"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAttached(t)
			ctx := context.Background()
			f.clock.Advance(time.Minute)
			tr := &state.Transition{
				Agent: "a1", To: state.StateAttached, Reason: "declared",
				Event: &state.NewEvent{Type: "agent.state", Agent: "a1", Ticket: "1", Payload: []byte(`{}`)},
			}
			tc.set(tr)

			changed, err := f.Agents.SetState(ctx, tr)
			require.NoError(t, err)
			assert.False(t, changed, "the state didn't change")

			assert.Equal(t, tc.want, f.context(t, "a1"))
			got, err := f.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			assert.Equal(t, t0.Add(time.Minute), got.StateSince)
			hist, err := f.Agents.History(ctx, "a1")
			require.NoError(t, err)
			assert.Len(t, hist, 2)
			evs, err := f.Events.ReadAfter(ctx, 0, 0)
			require.NoError(t, err)
			assert.Empty(t, evs)
		})
	}
}

// A transition SetState refuses writes none of its context.
func TestARefusedSetStateWritesNoContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *fixture)
		tr      state.Transition
		wantErr error
	}{
		{
			name:    "From doesn't match",
			tr:      state.Transition{From: state.StateIdle, To: state.StateWorking},
			wantErr: state.ErrConflict,
		},
		{
			name:    "From doesn't match, to the state it is in",
			tr:      state.Transition{From: state.StateIdle, To: state.StateAttached},
			wantErr: state.ErrConflict,
		},
		{
			name: "the agent has ended",
			prepare: func(t *testing.T, f *fixture) {
				t.Helper()
				f.setState(t, "a1", state.StateDone)
			},
			tr:      state.Transition{To: state.StateWorking},
			wantErr: state.ErrEnded,
		},
		{
			name:    "no such state",
			tr:      state.Transition{To: "nowhere"},
			wantErr: state.ErrInvalidTransition,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAttached(t)
			if tc.prepare != nil {
				tc.prepare(t, f)
			}
			tr := tc.tr
			tr.Agent = "a1"
			tr.Declared, tr.DeclaredSummary, tr.HoldsSlot = ptr("ask"), ptr("refused"), ptr(false)

			_, err := f.Agents.SetState(context.Background(), &tr)
			require.ErrorIs(t, err, tc.wantErr)
			assert.Equal(t, seeded, f.context(t, "a1"))
		})
	}
}

// A write that fails part way, after the agent's row is updated, takes the
// context down with the state: a crash can't leave one without the other.
func TestAFailedSetStateWritesNeitherStateNorContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		trigger string
		to      state.AgentState
		event   *state.NewEvent
		wantErr string
	}{
		{
			name: "the history row is refused",
			trigger: `CREATE TRIGGER no_history BEFORE INSERT ON agent_state_changes
				BEGIN SELECT RAISE(ABORT, 'history refused'); END`,
			to:      state.StateWorking,
			wantErr: "history refused",
		},
		{
			name: "the event is refused",
			trigger: `CREATE TRIGGER no_events BEFORE INSERT ON events
				BEGIN SELECT RAISE(ABORT, 'event refused'); END`,
			to:      state.StateWorking,
			event:   &state.NewEvent{Type: "agent.state", Agent: "a1", Ticket: "1", Payload: []byte(`{}`)},
			wantErr: "event refused",
		},
		{
			name: "ending, its asks can't be closed",
			trigger: `CREATE TRIGGER no_closing BEFORE UPDATE ON asks
				BEGIN SELECT RAISE(ABORT, 'asks refused'); END`,
			to:      state.StateDone,
			wantErr: "asks refused",
		},
		{
			name: "to the state it is in, the row is refused",
			trigger: `CREATE TRIGGER no_updates BEFORE UPDATE ON agent_runs
				BEGIN SELECT RAISE(ABORT, 'updates refused'); END`,
			to:      state.StateAttached,
			wantErr: "state: recording the declaration and slot of agent a1",
		},
		{
			name: "moving, its run is refused",
			trigger: `CREATE TRIGGER no_run_updates BEFORE UPDATE ON agent_runs
				BEGIN SELECT RAISE(ABORT, 'run refused'); END`,
			to:      state.StateWorking,
			wantErr: "state: recording the run of agent a1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAttached(t)
			ctx := context.Background()
			if tc.to.Ends() {
				_, err := f.Messages.Ask(ctx, &state.NewAsk{From: "a1", Question: "?"})
				require.NoError(t, err)
			}
			require.NoError(t, f.exec(t, tc.trigger))
			f.clock.Advance(time.Minute)

			_, err := f.Agents.SetState(ctx, &state.Transition{
				Agent: "a1", To: tc.to, Event: tc.event,
				Declared: ptr("ask"), DeclaredSummary: ptr("lost"), HoldsSlot: ptr(false),
			})
			require.ErrorContains(t, err, tc.wantErr)

			got, err := f.Agents.Get(ctx, "a1")
			require.NoError(t, err)
			assert.Equal(t, state.StateAttached, got.State)
			assert.Equal(t, t0.Add(time.Minute), got.StateSince)
			assert.Nil(t, got.EndedAt)
			assert.Equal(t, seeded, f.context(t, "a1"))
			hist, err := f.Agents.History(ctx, "a1")
			require.NoError(t, err)
			assert.Len(t, hist, 2)
		})
	}
}

// Moves racing on one agent are each written whole, one after another.
// Each move's context names the state it moves to, so every read, taken
// while they race, must find a context that matches the state; the history
// is one unbroken chain, and the context left is the last move's.
func TestConcurrentSetStatesWriteEachContextWithItsState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	const workers, moves = 4, 10
	other := map[state.AgentState]state.AgentState{
		state.StateStarting: state.StateWorking, state.StateWorking: state.StateIdle, state.StateIdle: state.StateWorking,
	}
	move := func(from state.AgentState, reason string) *state.Transition {
		to := other[from]
		reason += " to " + string(to)
		return &state.Transition{Agent: "a1", From: from, To: to, Reason: reason,
			Declared: ptr(reason), DeclaredSummary: ptr(string(to)), HoldsSlot: ptr(to == state.StateIdle)}
	}
	matches := func(a *state.Agent) bool {
		return a.DeclaredSummary == string(a.State) && a.HoldsSlot == (a.State == state.StateIdle) &&
			strings.HasSuffix(a.Declared, " to "+string(a.State))
	}
	_, err := f.Agents.SetState(ctx, move(state.StateStarting, "setup"))
	require.NoError(t, err)

	// The reader reads until the workers are done; they start only once it
	// has read, so it is reading while they race.
	done, reading, readerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var mismatched []string
	var reads int
	// Closed once, by the first read or by a failed one, whichever comes first.
	var startOnce sync.Once
	startWorkers := func() { startOnce.Do(func() { close(reading) }) }
	go func() {
		defer close(readerDone)
		for {
			a, err := f.Agents.Get(ctx, "a1")
			if err != nil {
				mismatched = append(mismatched, err.Error())
				startWorkers()
				return
			}
			reads++
			if !matches(a) {
				mismatched = append(mismatched, fmt.Sprintf("%s with %q/%q/%t", a.State, a.Declared, a.DeclaredSummary, a.HoldsSlot))
			}
			if reads == 1 {
				startWorkers()
			}
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	<-reading

	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for m := 0; m < moves; {
				cur, err := f.Agents.Get(ctx, "a1")
				if err != nil {
					errs[w] = err
					return
				}
				_, err = f.Agents.SetState(ctx, move(cur.State, fmt.Sprintf("%d/%d", w, m)))
				switch {
				case errors.Is(err, state.ErrConflict):
					// Another worker moved it first; try again from there.
				case err != nil:
					errs[w] = err
					return
				default:
					m++
				}
			}
		})
	}
	wg.Wait()
	close(done)
	<-readerDone
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Empty(t, mismatched, "of %d reads, these found a context that isn't their state's", reads)

	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	require.Len(t, hist, 2+workers*moves, "created, setup, and every worker's moves")
	for i := 1; i < len(hist); i++ {
		require.Equal(t, hist[i-1].To, hist[i].From, "the history breaks at %d", i)
	}
	last := hist[len(hist)-1]
	got, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, last.To, got.State)
	assert.Equal(t, last.Reason, got.Declared, "the context left is the last move's")
	assert.True(t, matches(got))
}

// An agent from before holds_slot existed keeps its row, holding no slot.
func TestTheHoldsSlotMigrationKeepsAnAgentsRow(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	before, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 8), Logger: discardLogger()})
	require.NoError(t, err)
	insertOldAgent(t, before, "a1", "1")
	require.NoError(t, sqlitextest.Exec(t, before, "UPDATE agents SET declared = 'done', declared_summary = 'shipped' WHERE id = 'a1'"))
	require.NoError(t, before.Close())

	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: discardLogger()})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	a, err := state.New(db, newFakeClock()).Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, "done", a.Declared)
	assert.Equal(t, "shipped", a.DeclaredSummary)
	assert.False(t, a.HoldsSlot)
}

// Migration 00011 moves each agent's run out of agents into agent_runs,
// keeping every value, and the agent's children, whole.
func TestTheAgentRunsMigrationKeepsEachAgentsRun(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	before, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 10), Logger: discardLogger()})
	require.NoError(t, err)
	insertOldAgent(t, before, "a1", "1")
	require.NoError(t, sqlitextest.Exec(t, before, `UPDATE agents SET nudge_count = 2, recoveries = 1, blocked_told = 1,
		declared = 'done', declared_summary = 'shipped', holds_slot = 1, parked_at = 7 WHERE id = 'a1'`))
	require.NoError(t, sqlitextest.Exec(t, before,
		"INSERT INTO agent_worktrees (agent_id, repo, path, is_primary) VALUES ('a1', 'r', '/w/t1-r', 1)"))
	insertOldAgent(t, before, "a2", "2")
	require.NoError(t, before.Close())

	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: discardLogger()})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	s := state.New(db, newFakeClock())
	a1, err := s.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, 2, a1.Nudges)
	assert.Equal(t, 1, a1.Recoveries)
	assert.True(t, a1.BlockedTold)
	assert.Equal(t, "done", a1.Declared)
	assert.Equal(t, "shipped", a1.DeclaredSummary)
	assert.True(t, a1.HoldsSlot)
	require.NotNil(t, a1.ParkedAt)
	assert.Equal(t, time.UnixMilli(7).UTC(), a1.ParkedAt.UTC())
	assert.Equal(t, []state.Worktree{{Repo: "r", Path: "/w/t1-r", Primary: true}}, a1.Worktrees)
	hist, err := s.Agents.History(ctx, "a1")
	require.NoError(t, err)
	assert.Len(t, hist, 1)

	a2, err := s.Agents.Get(ctx, "a2")
	require.NoError(t, err)
	assert.Zero(t, a2.Nudges)
	assert.Nil(t, a2.ParkedAt)
	// Foreign keys are back on, and a run goes with its agent.
	err = sqlitextest.Exec(t, db, "INSERT INTO agent_runs (agent_id) VALUES ('nobody')")
	assert.ErrorContains(t, err, "FOREIGN KEY")
	require.NoError(t, sqlitextest.Exec(t, db, "DELETE FROM agents WHERE id = 'a2'"))
	var runs int
	require.NoError(t, db.Reader().NewSelect().Table("agent_runs").ColumnExpr("count(*)").Scan(ctx, &runs))
	assert.Equal(t, 1, runs)
}
