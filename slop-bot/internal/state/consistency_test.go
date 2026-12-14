package state_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// A transition's event commits with the change it records, and only then:
// a follower never sees a state change that didn't happen.
func TestATransitionsEventCommitsWithIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	ev := func(to string) *state.NewEvent {
		return &state.NewEvent{Type: "agent.state", Agent: "a1", Ticket: "1", Payload: []byte(`{"to":"` + to + `"}`)}
	}

	changed, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking, Event: ev("working")})
	require.NoError(t, err)
	require.True(t, changed)
	// Already working: no change, so no event.
	changed, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking, Event: ev("again")})
	require.NoError(t, err)
	require.False(t, changed)
	// Refused: no change, so no event.
	_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", From: state.StateIdle, To: state.StateDone, Event: ev("refused")})
	require.ErrorIs(t, err, state.ErrConflict)
	// The history insert fails after the event's: both roll back.
	require.NoError(t, f.exec(t, `CREATE TRIGGER no_history BEFORE INSERT ON agent_state_changes
		WHEN NEW.to_state = 'idle' BEGIN SELECT RAISE(ABORT, 'history refused'); END`))
	_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateIdle, Event: ev("rolled back")})
	require.ErrorContains(t, err, "history refused")

	evs, err := f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.JSONEq(t, `{"to":"working"}`, string(evs[0].Payload))
	assert.Equal(t, state.EventType("agent.state"), evs[0].Type)
}

// An event that can't be appended fails the change it records: the two
// commit together or not at all.
func TestATransitionWhoseEventFailsIsNotMade(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking,
		Event: &state.NewEvent{Type: "agent.state", Payload: []byte("not json")}})
	require.Error(t, err)
	a, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.StateStarting, a.State)
	hist, err := f.Agents.History(ctx, "a1")
	require.NoError(t, err)
	assert.Len(t, hist, 1)
}

// The event is appended in SetState's transaction, and followers are woken
// once it commits.
func TestATransitionsEventWakesFollowers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	waiting := make(chan struct{})
	state.SetBeforeWait(f.Events, func() { close(waiting) })
	got := make(chan []state.Event, 1)
	go func() {
		evs, err := f.Events.Follow(ctx, 0, 0)
		assert.NoError(t, err)
		got <- evs
	}()
	<-waiting
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateWorking, Event: &state.NewEvent{Type: "agent.state"}})
	require.NoError(t, err)
	assert.Len(t, <-got, 1)
}

// A follower whose cursor pruning has passed is told so, rather than
// carrying on past events it never saw.
func TestAPrunedCursorIsAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	first := f.appendEvent(t, "a")
	second := f.appendEvent(t, "b")
	f.clock.Advance(time.Hour)
	kept := f.appendEvent(t, "c")
	_, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: f.clock.Now()})
	require.NoError(t, err)

	_, err = f.Events.ReadAfter(ctx, first, 0)
	require.ErrorIs(t, err, state.ErrCursorPruned)
	_, err = f.Events.Follow(ctx, first, 0)
	require.ErrorIs(t, err, state.ErrCursorPruned)

	// At or past the last one pruned, nothing was missed.
	evs, err := f.Events.ReadAfter(ctx, second, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{kept}, seqs(evs))
	// A follower that has seen nothing reads what is kept.
	evs, err = f.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{kept}, seqs(evs))
}

// Pruning the whole log doesn't take Latest back: a follower starting
// there would be told its cursor was pruned.
func TestLatestSurvivesPruningEverything(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	last := f.appendEvent(t, "a")
	f.clock.Advance(time.Hour)
	_, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 0, f.count(t, "events"))

	latest, err := f.Events.Latest(ctx)
	require.NoError(t, err)
	assert.Equal(t, last, latest)
	evs, err := f.Events.ReadAfter(ctx, latest, 0)
	require.NoError(t, err)
	assert.Empty(t, evs)
}

// Prune deletes in transactions of a chunk each, so a write that arrives
// mid-sweep goes between two of them instead of waiting out the sweep.
func TestPruneLetsOtherWritesInBetweenChunks(t *testing.T) {
	t.Parallel()
	var midSweep context.CancelFunc
	f := newFixture(t, func(o *sqlitex.Options) {
		// A write that would have to wait for the sweep gives up at once.
		o.OnWriteQueued = func() {
			if midSweep != nil {
				midSweep()
			}
		}
	})
	ctx := context.Background()
	for range 5 {
		f.appendEvent(t, "old")
	}
	f.clock.Advance(time.Hour)
	var between []error
	state.SetPruneChunk(f.Pruner, 2, func() {
		wctx, cancel := context.WithCancel(ctx)
		midSweep = cancel
		between = append(between, f.Settings.SetAutonomy(wctx, true))
		midSweep = nil
		cancel()
	})

	r, err := f.Pruner.Prune(ctx, &state.PruneCutoffs{Events: f.clock.Now()})
	require.NoError(t, err)
	assert.EqualValues(t, 5, r.Events)
	assert.EqualValues(t, 0, f.count(t, "events"))
	assert.Equal(t, []error{nil, nil}, between, "a write between two chunks had to wait")
}

// The schema holds an agent's lifecycle together whatever writes the row.
func TestTheSchemaRefusesAnInconsistentAgent(t *testing.T) {
	t.Parallel()
	for name, update := range map[string]string{
		"ended in a live state":    "UPDATE agents SET ended_at = 1 WHERE id = 'live'",
		"in an ending state, live": "UPDATE agents SET state = 'done' WHERE id = 'live'",
		"given up, not released":   "UPDATE agents SET given_up = 1 WHERE id = 'live'",
		"done, given up":           "UPDATE agents SET given_up = 1 WHERE id = 'done'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.createAgent(t, "live", "1")
			f.createAgent(t, "done", "2")
			f.setState(t, "done", state.StateDone)
			assert.ErrorContains(t, f.exec(t, update), "CHECK constraint failed")
		})
	}
	// Only a live agent is parked: the rule spans agents and agent_runs, so
	// triggers keep it, from either side.
	for name, tc := range map[string]struct{ update, want string }{
		"parked once ended": {"UPDATE agent_runs SET parked_at = 1 WHERE agent_id = 'done'", "an ended agent can't be parked"},
		"ended while parked": {
			"UPDATE agents SET state = 'done', ended_at = 1 WHERE id = 'parked'", "a parked agent can't end",
		},
		"a parked run inserted for an ended agent": {
			"DELETE FROM agent_runs WHERE agent_id = 'done'; INSERT INTO agent_runs (agent_id, parked_at) VALUES ('done', 1)",
			"an ended agent can't be parked",
		},
		"a parked run moved to an ended agent": {
			"DELETE FROM agent_runs WHERE agent_id = 'done'; UPDATE agent_runs SET agent_id = 'done' WHERE agent_id = 'parked'",
			"an ended agent can't be parked",
		},
		"a run of no agent": {"INSERT INTO agent_runs DEFAULT VALUES", "NOT NULL constraint failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.createAgent(t, "parked", "1")
			f.createAgent(t, "done", "2")
			f.setState(t, "done", state.StateDone)
			require.NoError(t, f.Agents.SetParked(context.Background(), "parked", true))
			assert.ErrorContains(t, f.exec(t, tc.update), tc.want)
		})
	}
	// What the stores write is allowed.
	f := newFixture(t)
	f.createAgent(t, "a", "1")
	require.NoError(t, f.exec(t, "UPDATE agent_runs SET parked_at = 1 WHERE agent_id = 'a'"))
	_, err := f.Agents.SetState(context.Background(), &state.Transition{Agent: "a", To: state.StateReleased, GivenUp: true})
	require.NoError(t, err)
}

func TestSetStateRefusesWhatNoAgentCanDo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	_, err := f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: "napping"})
	require.ErrorIs(t, err, state.ErrInvalidTransition)
	a, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, state.StateStarting, a.State)
	assert.Nil(t, a.EndedAt)

	// GivenUp goes with a release only; any other ending ignores it, so the
	// schema's CHECK on given_up holds.
	_, err = f.Agents.SetState(ctx, &state.Transition{Agent: "a1", To: state.StateDone, GivenUp: true})
	require.NoError(t, err)

	n := newAgent("a2", "2")
	n.State = "napping"
	_, err = f.Agents.Create(ctx, n)
	require.ErrorIs(t, err, state.ErrInvalidTransition)
}

// An agent that ends while parked is unparked: it has no process to be
// parked from, and status mustn't call it parked.
func TestEndingAParkedAgentUnparksIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.createAgent(t, "a1", "1")
	require.NoError(t, f.Agents.SetParked(ctx, "a1", true))
	f.setState(t, "a1", state.StateDone)
	a, err := f.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Nil(t, a.ParkedAt)
}

// Migration 00006 rebuilds agents to add its CHECKs. Its children reference
// it ON DELETE CASCADE, so a rebuild with foreign keys on would delete every
// worktree and state change with the old table.
func TestTheConstraintsMigrationKeepsEveryAgentsRows(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/state.db"
	ctx := context.Background()
	before, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: migrationsUpTo(t, 5), Logger: discardLogger()})
	require.NoError(t, err)
	insertOldAgent(t, before, "a1", "1")
	require.NoError(t, sqlitextest.Exec(t, before,
		"INSERT INTO agent_worktrees (agent_id, repo, path, is_primary) VALUES ('a1', 'r', '/w/t1-r', 1)"))
	insertOldAgent(t, before, "a2", "2")
	// An older binary ended an agent and left it parked.
	require.NoError(t, sqlitextest.Exec(t, before, "UPDATE agents SET parked_at = 5, state = 'done', ended_at = 6 WHERE id = 'a2'"))
	require.NoError(t, before.Close())

	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: path, Migrations: state.Migrations(), Logger: discardLogger()})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	s := state.New(db, newFakeClock())
	a1, err := s.Agents.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, []state.Worktree{{Repo: "r", Path: "/w/t1-r", Primary: true}}, a1.Worktrees)
	hist, err := s.Agents.History(ctx, "a1")
	require.NoError(t, err)
	assert.Len(t, hist, 1)
	a2, err := s.Agents.Get(ctx, "a2")
	require.NoError(t, err)
	assert.Nil(t, a2.ParkedAt)
	// Foreign keys are back on: a worktree of no agent is refused.
	err = sqlitextest.Exec(t, db, "INSERT INTO agent_worktrees (agent_id, repo, path) VALUES ('nobody', 'r', '/x')")
	assert.ErrorContains(t, err, "FOREIGN KEY")
	// And the new CHECKs hold.
	assert.ErrorContains(t, sqlitextest.Exec(t, db, "UPDATE agents SET ended_at = 1 WHERE id = 'a1'"), "CHECK")
}

// The reads the indexes are for use them, rather than scanning the table.
func TestTheHotQueriesUseTheirIndexes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for query, index := range map[string]string{
		// LatestForTicket and ReleasedForTicket, which read ended agents.
		"SELECT * FROM agents WHERE ticket_id = '1' ORDER BY created_at DESC, rowid DESC LIMIT 1":     "agents_ticket",
		"SELECT count(*) FROM agents WHERE ticket_id = '1' AND state = 'released' AND given_up = 0":   "agents_ticket",
		"SELECT rowid FROM messages WHERE status <> 'queued' AND coalesce(read_at, delivered_at) < 5": "messages_done_at",
		"SELECT message_id FROM asks WHERE answer_message_id = 5":                                     "asks_answer",
	} {
		var plan []struct {
			ID      int    `bun:"id"`
			Parent  int    `bun:"parent"`
			NotUsed int    `bun:"notused"`
			Detail  string `bun:"detail"`
		}
		require.NoError(t, f.db.Reader().NewRaw("EXPLAIN QUERY PLAN "+query).Scan(context.Background(), &plan))
		var details []string
		for _, p := range plan {
			details = append(details, p.Detail)
		}
		assert.Condition(t, func() bool {
			for _, d := range details {
				if strings.Contains(d, index) {
					return true
				}
			}
			return false
		}, "%s: plan %q doesn't use %s", query, details, index)
	}
}
