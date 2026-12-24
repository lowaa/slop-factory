package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// AgentState is where an agent is in its life. See the design doc, "States".
type AgentState string

const (
	StateStarting     AgentState = "starting"
	StateRefining     AgentState = "refining"
	StateWorking      AgentState = "working"
	StateIdle         AgentState = "idle"
	StateWaitingUser  AgentState = "waiting_user"
	StateDiscussion   AgentState = "discussion"
	StateWaitingMerge AgentState = "waiting_merge"
	StateAttached     AgentState = "attached"
	StateReleased     AgentState = "released"
	StateDone         AgentState = "done"
	StateStalled      AgentState = "stalled"
	StateExited       AgentState = "exited"
	StateCrashed      AgentState = "crashed"
)

// Ends reports whether entering s ends the agent: slop-bot no longer runs
// it, and it can't change state again. exited and crashed don't: the daemon
// may resume a harness that died.
func (s AgentState) Ends() bool { return s == StateDone || s == StateReleased }

// Valid reports whether s is one of the states above.
func (s AgentState) Valid() bool {
	switch s {
	case StateStarting, StateRefining, StateWorking, StateIdle, StateWaitingUser, StateDiscussion,
		StateWaitingMerge, StateAttached, StateReleased, StateDone, StateStalled, StateExited, StateCrashed:
		return true
	default:
		return false
	}
}

// Mode is how the agent's harness is being driven.
type Mode string

const (
	ModeProgrammatic Mode = "programmatic"
	// ModeAttached is a person's TUI holding the attach lease.
	ModeAttached Mode = "attached"
)

// Pool is the concurrency pool an agent's slot comes from.
type Pool string

const (
	PoolNormal Pool = "normal"
	PoolUrgent Pool = "urgent"
	PoolLead   Pool = "lead"
	PoolDev    Pool = "dev"
	PoolReview Pool = "review"
)

// Worktree is one of an agent's git worktrees.
type Worktree struct {
	Repo   string
	Path   string
	Branch string
	// Primary is the harness's cwd; an agent has at most one.
	Primary bool
}

// Lease is an attach: who holds the agent's TUI hand-over, and until when.
type Lease struct {
	Holder    string
	ExpiresAt time.Time
}

// Agent is one agent's record.
type Agent struct {
	ID             ident.AgentID
	Ticket         ident.TicketID
	Harness        string
	Driver         string
	Model          string
	Effort         string
	ConversationID string
	// ConversationDir is the cwd the conversation started in, where it is
	// resumed; "" for a record from before it was kept.
	ConversationDir string
	Mode            Mode
	// Lease is set exactly when Mode is ModeAttached.
	Lease *Lease
	// TUISession is the tmux session name, for TUI drivers.
	TUISession   string
	Pool         Pool
	State        AgentState
	StateSince   time.Time
	ProgressNote string
	MovedTo      MoveTarget
	// HandoverFrom is the predecessor until the first message goes through.
	HandoverFrom ident.AgentID
	// Discussing is whether the agent is still to hear how its ticket's
	// discussion was resolved. Only kept where several hosts share the
	// tickets, as the user may resolve it on another.
	Discussing bool
	// Run is what the agent's machine keeps of its run beside its state.
	Run
	Worktrees []Worktree
	CreatedAt time.Time
	// EndedAt is set once the agent entered a state that Ends.
	EndedAt *time.Time
}

// Run is what an agent's machine keeps of its run beside its state, in
// agent_runs: its commit hook writes it whole with each move.
type Run struct {
	// Nudges counts the nudges in a row: the agent stopped without saying
	// why.
	Nudges int
	// Recoveries counts resumes after the harness died, since the agent last
	// finished a turn.
	Recoveries int
	// BlockedTold is whether the agent was last told its ticket is blocked.
	BlockedTold bool
	// Declared and DeclaredSummary are what the agent declared (done, ask,
	// ...), for its turn's end or its hand-back, across a daemon restart.
	Declared        string
	DeclaredSummary string
	// HoldsSlot is whether the agent keeps its slot into its next turn, as a
	// hand-back from an attach does.
	HoldsSlot bool
	// LimitWait distinguishes an idle agent awaiting its plan reset.
	LimitWait bool
	// NetworkSince is when the agent's harness lost its API, nil while it has
	// it, and NetworkTries the turns that failed for it since.
	NetworkSince *time.Time
	NetworkTries int
	// NetworkRetryAt is when the turn of an idle agent waiting for the
	// network is due again; nil for any other agent.
	NetworkRetryAt *time.Time
	// ParkedAt is when the agent was stopped to free a process past
	// max_live; nil while it has one.
	ParkedAt *time.Time
}

// NewAgent is what Create needs.
type NewAgent struct {
	ID         ident.AgentID
	Ticket     ident.TicketID
	Harness    string
	Driver     string
	Model      string
	Effort     string
	TUISession string
	Pool       Pool
	// State is the first state, usually starting.
	State  AgentState
	Reason string
	// TokenHash is control.HashToken of the agent's token: state.db stores
	// only the hash, so a leaked file leaks no live credential.
	TokenHash    string
	Worktrees    []Worktree
	HandoverFrom ident.AgentID
	// BlockedTold is whether the agent's first message tells it the ticket
	// is blocked.
	BlockedTold bool
}

// Transition is a state change SetState makes.
type Transition struct {
	Agent ident.AgentID
	// From, when set, makes the change conditional: it fails with
	// ErrConflict unless the agent is in From. Two goroutines racing to move
	// the same agent then can't both win.
	From   AgentState
	To     AgentState
	Reason string
	// GivenUp marks a move to released as slop-bot giving up on the agent,
	// not a person taking its ticket over (see ReleasedForTicket). A move to
	// any other state ignores it.
	GivenUp bool
	// Event, when set, is appended to the event log in the transaction that
	// makes the change, and only if it does: a follower never sees a state
	// change that didn't happen, or misses one that did.
	Event *NewEvent

	// Run, when set, is written whole in the same transaction as the
	// state, so a crash can't leave the agent's run disagreeing with the
	// state it goes with; it is written even when the agent is already in
	// To. nil leaves the stored run as it is. An ending unparks it whatever
	// it says: an ended agent has no process to free.
	Run *Run
}

// StateChange is one entry in an agent's state history.
type StateChange struct {
	ID    int64
	Agent ident.AgentID
	// From is empty for the agent's first state.
	From   AgentState
	To     AgentState
	Reason string
	At     time.Time
}

// LeaseHeldError is AcquireLease refusing because someone else holds the
// lease. It matches ErrConflict.
type LeaseHeldError struct {
	Holder    string
	ExpiresAt time.Time
}

func (e *LeaseHeldError) Error() string {
	return fmt.Sprintf("state: attach lease held by %s until %s", e.Holder, e.ExpiresAt.Format(time.RFC3339))
}

// Is makes errors.Is(err, ErrConflict) hold.
func (e *LeaseHeldError) Is(target error) bool { return target == ErrConflict }

type agentRow struct {
	bun.BaseModel `bun:"table:agents"`

	ID              string `bun:"id,pk"`
	TicketID        string `bun:"ticket_id"`
	Harness         string `bun:"harness"`
	Driver          string `bun:"driver"`
	Model           string `bun:"model"`
	Effort          string `bun:"effort"`
	ConversationID  string `bun:"conversation_id"`
	ConversationDir string `bun:"conversation_dir"`
	Mode            string `bun:"mode"`
	LeaseHolder     string `bun:"lease_holder"`
	LeaseExpiresAt  *int64 `bun:"lease_expires_at"`
	TUISession      string `bun:"tui_session"`
	Pool            string `bun:"pool"`
	State           string `bun:"state"`
	StateSince      int64  `bun:"state_since"`
	ProgressNote    string `bun:"progress_note"`
	TokenHash       string `bun:"token_hash"`
	CreatedAt       int64  `bun:"created_at"`
	EndedAt         *int64 `bun:"ended_at"`
	MovedTo         string `bun:"moved_to"`
	MoveModel       string `bun:"move_model"`
	MoveEffort      string `bun:"move_effort"`
	MoveTurning     bool   `bun:"move_turning"`
	HandoverFrom    string `bun:"handover_from"`
	Discussing      bool   `bun:"discussing"`
	// Run is joined by the reads that load whole agents (one, readMany).
	Run *runRow `bun:"rel:has-one,join:id=agent_id"`
}

// runRow is what the agent's machine keeps of its run beside its state:
// one per agent, created with it, written with each state move.
type runRow struct {
	bun.BaseModel `bun:"table:agent_runs,alias:run"`

	AgentID     string `bun:"agent_id,pk"`
	Nudges      int    `bun:"nudges"`
	Recoveries  int    `bun:"recoveries"`
	BlockedTold bool   `bun:"blocked_told"`
	Declared    string `bun:"declared"`
	DeclaredSum string `bun:"declared_summary"`
	HoldsSlot   bool   `bun:"holds_slot"`
	LimitWait   bool   `bun:"limit_wait"`
	ParkedAt    *int64 `bun:"parked_at"`

	NetworkSince   *int64 `bun:"network_since"`
	NetworkTries   int    `bun:"network_tries"`
	NetworkRetryAt *int64 `bun:"network_retry_at"`
}

func (r *runRow) run() Run {
	return Run{
		Nudges: r.Nudges, Recoveries: r.Recoveries, BlockedTold: r.BlockedTold,
		Declared: r.Declared, DeclaredSummary: r.DeclaredSum, HoldsSlot: r.HoldsSlot, LimitWait: r.LimitWait,
		ParkedAt:     ms.DecodePtr(r.ParkedAt),
		NetworkSince: ms.DecodePtr(r.NetworkSince), NetworkTries: r.NetworkTries, NetworkRetryAt: ms.DecodePtr(r.NetworkRetryAt),
	}
}

func (r *agentRow) agent() *Agent {
	a := &Agent{
		ID:              ident.AgentID(r.ID),
		Ticket:          ident.TicketID(r.TicketID),
		Harness:         r.Harness,
		Driver:          r.Driver,
		Model:           r.Model,
		Effort:          r.Effort,
		ConversationID:  r.ConversationID,
		ConversationDir: r.ConversationDir,
		Mode:            Mode(r.Mode),
		TUISession:      r.TUISession,
		Pool:            Pool(r.Pool),
		State:           AgentState(r.State),
		StateSince:      ms.Decode(r.StateSince),
		ProgressNote:    r.ProgressNote,
		CreatedAt:       ms.Decode(r.CreatedAt),
		EndedAt:         ms.DecodePtr(r.EndedAt),
		MovedTo:         MoveTarget{Harness: r.MovedTo, Model: r.MoveModel, Effort: r.MoveEffort, Turning: r.MoveTurning},
		HandoverFrom:    ident.AgentID(r.HandoverFrom),
		Discussing:      r.Discussing,
	}
	if r.Run != nil {
		a.Run = r.Run.run()
	}
	if r.LeaseExpiresAt != nil {
		a.Lease = &Lease{Holder: r.LeaseHolder, ExpiresAt: ms.Decode(*r.LeaseExpiresAt)}
	}
	return a
}

type worktreeRow struct {
	bun.BaseModel `bun:"table:agent_worktrees"`

	AgentID   string `bun:"agent_id,pk"`
	Repo      string `bun:"repo,pk"`
	Path      string `bun:"path"`
	Branch    string `bun:"branch"`
	IsPrimary bool   `bun:"is_primary"`
}

type stateChangeRow struct {
	bun.BaseModel `bun:"table:agent_state_changes"`

	ID        int64   `bun:"id,pk,autoincrement"`
	AgentID   string  `bun:"agent_id"`
	FromState *string `bun:"from_state"`
	ToState   string  `bun:"to_state"`
	Reason    string  `bun:"reason"`
	At        int64   `bun:"at"`
}

// Agents is the agents table, with its runs (agent_runs), worktrees and
// state history.
type Agents struct {
	db     *sqlitex.DB
	clock  clock.Clock
	events *Events
}

// Create records a new agent, its worktrees and its first state change in
// one transaction. A ticket that already has a live agent, a taken id, or a
// reused token hash is ErrConflict.
func (a *Agents) Create(ctx context.Context, n *NewAgent) (*Agent, error) {
	if n.State.Ends() || !n.State.Valid() {
		return nil, fmt.Errorf("%w: an agent can't start in %q", ErrInvalidTransition, n.State)
	}
	at := now(a.clock)
	row := &agentRow{
		ID: string(n.ID), TicketID: string(n.Ticket), HandoverFrom: string(n.HandoverFrom),
		Harness: n.Harness, Driver: n.Driver, Model: n.Model, Effort: n.Effort,
		Mode: string(ModeProgrammatic), TUISession: n.TUISession,
		Pool: string(n.Pool), State: string(n.State), StateSince: ms.Encode(at),
		TokenHash: n.TokenHash, CreatedAt: ms.Encode(at),
	}
	run := &runRow{AgentID: string(n.ID), BlockedTold: n.BlockedTold}
	var created *Agent
	err := a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if _, err := tx.NewInsert().Model(row).Exec(ctx); err != nil {
			if sqlitex.IsUniqueViolation(err) {
				return fmt.Errorf("%w: creating agent %s for ticket %s: %w", ErrConflict, n.ID, n.Ticket, err)
			}
			return fmt.Errorf("state: creating agent %s: %w", n.ID, err)
		}
		if _, err := tx.NewInsert().Model(run).Exec(ctx); err != nil {
			return fmt.Errorf("state: creating the run of agent %s: %w", n.ID, err)
		}
		for i := range n.Worktrees {
			if err := insertWorktree(ctx, tx, n.ID, &n.Worktrees[i]); err != nil {
				return err
			}
		}
		if err := insertStateChange(ctx, tx, &stateChangeRow{
			AgentID: row.ID, ToState: row.State, Reason: n.Reason, At: row.CreatedAt,
		}); err != nil {
			return err
		}
		// Read back in the transaction, so the worktrees come in the order
		// every read gives them, and a failed read-back can't report failure
		// for an agent that was committed.
		var err error
		created, err = a.one(ctx, tx, func(q *bun.SelectQuery) *bun.SelectQuery { return q.Where("id = ?", row.ID) })
		return err
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Get returns the agent with id, ended or not.
func (a *Agents) Get(ctx context.Context, id ident.AgentID) (*Agent, error) {
	return a.readOne(ctx, func(q *bun.SelectQuery) *bun.SelectQuery { return q.Where("id = ?", string(id)) })
}

// AgentForTokenHash returns who holds the token whose control.HashToken is
// hash: socket auth (control.TokenResolver). Only a live agent's token
// identifies anyone; an ended agent's is ErrNotFound.
func (a *Agents) AgentForTokenHash(ctx context.Context, hash string) (ident.Principal, error) {
	ag, err := a.readOne(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("token_hash = ?", hash).Where("ended_at IS NULL")
	})
	if err != nil {
		return ident.Principal{}, err
	}
	return ident.AgentPrincipal(ag.ID, ag.Ticket), nil
}

// LiveForTicket returns the ticket's live agent.
func (a *Agents) LiveForTicket(ctx context.Context, ticket ident.TicketID) (*Agent, error) {
	return a.readOne(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("ticket_id = ?", string(ticket)).Where("ended_at IS NULL")
	})
}

// ReleasedForTicket reports whether the ticket's agent was released to a
// person (`attach --no-resume`). The ticket stays assigned, so without this
// the scheduler would start a new agent on work a person has taken over.
// An agent slop-bot gave up on doesn't count: its ticket is the user's to
// requeue.
func (a *Agents) ReleasedForTicket(ctx context.Context, ticket ident.TicketID) (bool, error) {
	n, err := a.db.Reader().NewSelect().Table("agents").
		Where("ticket_id = ?", string(ticket)).Where("state = ?", string(StateReleased)).Where("given_up = 0").Count(ctx)
	if err != nil {
		return false, fmt.Errorf("state: checking ticket %s for a released agent: %w", ticket, err)
	}
	return n > 0, nil
}

// Taken is which of tickets have an agent already: a live one, or one
// released to a person (ReleasedForTicket). It is the scheduler's question
// of every eligible ticket at once, asked in one query rather than two per
// ticket.
func (a *Agents) Taken(ctx context.Context, tickets []ident.TicketID) (map[ident.TicketID]bool, error) {
	return a.ticketsWhere(ctx, "checking %d tickets for agents", tickets, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("ended_at IS NULL OR (state = ? AND given_up = 0)", string(StateReleased))
	})
}

// ticketsWhere is which of tickets have an agent row where selects, in
// one query; what names the read in its error, with the count of tickets.
func (a *Agents) ticketsWhere(ctx context.Context, what string, tickets []ident.TicketID, where func(*bun.SelectQuery) *bun.SelectQuery) (map[ident.TicketID]bool, error) {
	out := map[ident.TicketID]bool{}
	if len(tickets) == 0 {
		return out, nil
	}
	var rows []string
	err := a.db.Reader().NewSelect().TableExpr("agents AS a").ColumnExpr("a.ticket_id").Distinct().
		Where("a.ticket_id IN (?)", bun.List(tickets)).Apply(where).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("state: "+what+": %w", len(tickets), err)
	}
	for _, t := range rows {
		out[ident.TicketID(t)] = true
	}
	return out, nil
}

// LatestForTicket returns the ticket's newest agent, live or ended: whose
// transcript a ticket's id names, and whether the ticket was ever started.
func (a *Agents) LatestForTicket(ctx context.Context, ticket ident.TicketID) (*Agent, error) {
	return a.readOne(ctx, func(q *bun.SelectQuery) *bun.SelectQuery {
		// rowid breaks a tie between agents created in the same millisecond.
		return q.Where("ticket_id = ?", string(ticket)).OrderExpr("agent_row.created_at DESC, agent_row.rowid DESC")
	})
}

// ForTicket returns every agent the ticket has had, oldest first: its
// harness history.
func (a *Agents) ForTicket(ctx context.Context, ticket ident.TicketID) ([]*Agent, error) {
	return a.readMany(ctx, "listing a ticket's agents", func(q *bun.SelectQuery) *bun.SelectQuery {
		// rowid breaks a tie between agents created in the same millisecond.
		return q.Where("ticket_id = ?", string(ticket)).OrderExpr("agent_row.created_at, agent_row.rowid")
	})
}

// PendingMove selects the newest agent on a ticket when a handover
// still needs a successor. Scheduling and retention must agree.
const PendingMove = `(a.moved_to <> '' OR (a.state = 'released' AND a.handover_from <> '')) AND a.ended_at IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM agents b WHERE b.ticket_id = a.ticket_id AND
	(b.created_at > a.created_at OR (b.created_at = a.created_at AND b.rowid > a.rowid)))`

// Moved finds tickets still owed a successor. A failed start leaves the
// handover pending so a ticket already in progress can be retried.
func (a *Agents) Moved(ctx context.Context, tickets []ident.TicketID) (map[ident.TicketID]bool, error) {
	return a.ticketsWhere(ctx, "checking %d tickets for moves", tickets, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where(PendingMove)
	})
}

// MoveTarget records the unresolved ticket fields that commit the move,
// and whether the old agent had a turn to finish.
type MoveTarget struct {
	Harness, Model, Effort string
	Turning                bool
}

// SetMovedTo marks a live agent before asking it to stop. A zero target
// clears a move whose ticket update failed.
func (a *Agents) SetMovedTo(ctx context.Context, id ident.AgentID, dest MoveTarget) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("moved_to = ?", dest.Harness).Set("move_model = ?", dest.Model).
			Set("move_effort = ?", dest.Effort).Set("move_turning = ?", dest.Turning)
	})
}

// ArmRevival gives an ended agent a handover target so the scheduler starts
// its successor, using the ended agent as the source of the handover. It is
// how a comment or decision revives an owner that had already ended.
func (a *Agents) ArmRevival(ctx context.Context, id ident.AgentID, dest MoveTarget) error {
	err := a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var cur agentRow
		if err := tx.NewSelect().Model(&cur).Column("ended_at", "moved_to").Where("id = ?", string(id)).Scan(ctx); err != nil {
			return notFound(err, "agent %s", id)
		}
		if cur.EndedAt == nil {
			return fmt.Errorf("%w: agent %s is live", ErrConflict, id)
		}
		if cur.MovedTo != "" {
			return nil
		}
		_, err := tx.NewUpdate().Table("agents").
			Set("moved_to = ?", dest.Harness).Set("move_model = ?", dest.Model).
			Set("move_effort = ?", dest.Effort).Set("move_turning = ?", dest.Turning).
			Where("id = ?", string(id)).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("state: arming agent %s for revival: %w", id, err)
	}
	return nil
}

// HandoverComplete prevents a later release from repeating a handover.
func (a *Agents) HandoverComplete(ctx context.Context, id ident.AgentID) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("handover_from = ''")
	})
}

// ListLive returns every agent that hasn't ended, oldest first: the ones the
// daemon takes on at start (resumed, or left parked).
func (a *Agents) ListLive(ctx context.Context) ([]*Agent, error) {
	return a.readMany(ctx, "listing live agents", func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("ended_at IS NULL").Order("created_at", "id")
	})
}

// WithWorktrees returns every agent, live or ended, that still has a
// worktree recorded, oldest first: an ended agent's are those its cleanup
// kept.
func (a *Agents) WithWorktrees(ctx context.Context) ([]*Agent, error) {
	return a.readMany(ctx, "listing agents with worktrees", func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("EXISTS (SELECT 1 FROM agent_worktrees w WHERE w.agent_id = agent_row.id)").
			// rowid breaks a tie between agents created in the same millisecond.
			OrderExpr("agent_row.created_at, agent_row.rowid")
	})
}

// ExpiredLeases returns the attached agents whose lease expired at or
// before at, for the daemon to hand back.
func (a *Agents) ExpiredLeases(ctx context.Context, at time.Time) ([]*Agent, error) {
	return a.readMany(ctx, "listing expired leases", func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("mode = ?", string(ModeAttached)).Where("lease_expires_at <= ?", ms.Encode(at)).
			Order("lease_expires_at", "id")
	})
}

// SetState moves an agent to t.To and appends the change to its history
// (and t.Event to the event log), writing t.Run with it, in one
// transaction. It reports false when the agent is already in t.To: then
// only t.Run is written, with no history row or event, so StateSince keeps
// meaning "in this state since". An ended
// agent is ErrEnded; a t.From that doesn't match is ErrConflict; an unknown
// t.To is ErrInvalidTransition; none of these writes anything. Ending an
// agent unparks it: an ended agent has no process to free.
func (a *Agents) SetState(ctx context.Context, t *Transition) (bool, error) {
	if err := t.check(); err != nil {
		return false, err
	}
	changed := false
	err := a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var cur agentRow
		if err := tx.NewSelect().Model(&cur).Column("state", "ended_at").Where("id = ?", string(t.Agent)).Scan(ctx); err != nil {
			return notFound(err, "agent %s", t.Agent)
		}
		switch {
		case cur.EndedAt != nil:
			return fmt.Errorf("%w: agent %s is %s", ErrEnded, t.Agent, cur.State)
		case t.From != "" && AgentState(cur.State) != t.From:
			return fmt.Errorf("%w: agent %s is %s, not %s", ErrConflict, t.Agent, cur.State, t.From)
		case AgentState(cur.State) == t.To:
			return a.setContext(ctx, tx, t)
		}
		if err := a.move(ctx, tx, t, AgentState(cur.State)); err != nil {
			return err
		}
		changed = true
		return nil
	})
	// A commit that fails after move undoes it too.
	return changed && err == nil, err
}

// check refuses a transition no agent can make, whatever its state.
func (t *Transition) check() error {
	if !t.To.Valid() {
		return fmt.Errorf("%w: %q isn't a state", ErrInvalidTransition, t.To)
	}
	return nil
}

// move writes t, from from, and what goes with it: an ending closes the
// agent's asks and unparks it, and the history and t.Event are appended.
func (a *Agents) move(ctx context.Context, tx *sqlitex.Tx, t *Transition, from AgentState) error {
	at := ms.Encode(now(a.clock))
	// Before the agents row ends: an ended agent can't be parked.
	if run := t.runUpdate(tx, t.To.Ends()); run != nil {
		if _, err := run.Exec(ctx); err != nil {
			return fmt.Errorf("state: recording the run of agent %s: %w", t.Agent, err)
		}
	}
	q := tx.NewUpdate().Table("agents").Set("state = ?", string(t.To)).Set("state_since = ?", at).Where("id = ?", string(t.Agent))
	if t.To.Ends() {
		q = q.Set("ended_at = ?", at)
	}
	if t.GivenUp && t.To == StateReleased {
		q = q.Set("given_up = 1")
	}
	if _, err := q.Exec(ctx); err != nil {
		return fmt.Errorf("state: setting agent %s to %s: %w", t.Agent, t.To, err)
	}
	if t.To.Ends() {
		if _, err := closeAsksOf(ctx, tx, AgentParty(t.Agent), at, nil, allAsks); err != nil {
			return err
		}
	}
	prev := string(from)
	if err := insertStateChange(ctx, tx, &stateChangeRow{
		AgentID: string(t.Agent), FromState: &prev, ToState: string(t.To), Reason: t.Reason, At: at,
	}); err != nil {
		return err
	}
	if t.Event != nil {
		if _, err := a.events.appendTx(ctx, tx, t.Event); err != nil {
			return err
		}
	}
	return nil
}

// setContext writes t's run for an agent already in t.To, if it sets one.
func (a *Agents) setContext(ctx context.Context, tx *sqlitex.Tx, t *Transition) error {
	q := t.runUpdate(tx, false)
	if q == nil {
		return nil
	}
	if _, err := q.Exec(ctx); err != nil {
		return fmt.Errorf("state: recording the run of agent %s: %w", t.Agent, err)
	}
	return nil
}

// runUpdate is the update of t's agent's run that t makes, unparking it if
// unpark, or nil for none.
func (t *Transition) runUpdate(tx *sqlitex.Tx, unpark bool) *bun.UpdateQuery {
	if t.Run == nil && !unpark {
		return nil
	}
	q := tx.NewUpdate().Table("agent_runs").Where("agent_id = ?", string(t.Agent))
	if r := t.Run; r != nil {
		q = q.Set("nudges = ?", r.Nudges).Set("recoveries = ?", r.Recoveries).Set("blocked_told = ?", r.BlockedTold).
			Set("declared = ?", r.Declared).Set("declared_summary = ?", r.DeclaredSummary).Set("holds_slot = ?", r.HoldsSlot).Set("limit_wait = ?", r.LimitWait).
			Set("network_since = ?", ms.EncodePtr(r.NetworkSince)).Set("network_tries = ?", r.NetworkTries).
			Set("network_retry_at = ?", ms.EncodePtr(r.NetworkRetryAt))
		if !unpark {
			q = q.Set("parked_at = ?", ms.EncodePtr(r.ParkedAt))
		}
	}
	if unpark {
		q = q.Set("parked_at = NULL")
	}
	return q
}

// History returns an agent's state changes, oldest first.
func (a *Agents) History(ctx context.Context, id ident.AgentID) ([]StateChange, error) {
	var rows []stateChangeRow
	if err := a.db.Reader().NewSelect().Model(&rows).Where("agent_id = ?", string(id)).Order("id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("state: reading history of agent %s: %w", id, err)
	}
	return sqlitex.MapRows(rows, (*stateChangeRow).change), nil
}

func (r *stateChangeRow) change() StateChange {
	c := StateChange{ID: r.ID, Agent: ident.AgentID(r.AgentID), To: AgentState(r.ToState), Reason: r.Reason, At: ms.Decode(r.At)}
	if r.FromState != nil {
		c.From = AgentState(*r.FromState)
	}
	return c
}

// SetConversation records the harness's conversation id and the cwd it
// runs in, which resume the agent after a restart or an attach.
func (a *Agents) SetConversation(ctx context.Context, id ident.AgentID, conversation, dir string) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("conversation_id = ?", conversation).Set("conversation_dir = ?", dir)
	})
}

// RotateTokenHash replaces the agent's token hash. state.db keeps only
// hashes, so an agent resumed after a daemon restart gets a fresh token,
// and the old one stops resolving.
func (a *Agents) RotateTokenHash(ctx context.Context, id ident.AgentID, hash string) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("token_hash = ?", hash)
	})
}

// SetProgressNote records the agent's own one-line note.
func (a *Agents) SetProgressNote(ctx context.Context, id ident.AgentID, note string) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("progress_note = ?", note)
	})
}

// SetDiscussing records whether a live agent is to hear how its ticket's
// discussion was resolved.
func (a *Agents) SetDiscussing(ctx context.Context, id ident.AgentID, on bool) error {
	return a.updateLive(ctx, id, func(q *bun.UpdateQuery) *bun.UpdateQuery {
		return q.Set("discussing = ?", on)
	})
}

// AddWorktree records one more worktree for a live agent. A repo or path it
// already has, or a second primary, is ErrConflict.
func (a *Agents) AddWorktree(ctx context.Context, id ident.AgentID, w *Worktree) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := requireLive(ctx, tx, id); err != nil {
			return err
		}
		return insertWorktree(ctx, tx, id, w)
	})
}

// RemoveWorktree forgets a worktree once it is removed from disk. It works
// on ended agents too, since cleanup runs after the ticket ends, and an
// ended agent's row is pruned only once it has no worktrees left.
func (a *Agents) RemoveWorktree(ctx context.Context, id ident.AgentID, repo string) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewDelete().Model((*worktreeRow)(nil)).
			Where("agent_id = ?", string(id)).Where("repo = ?", repo).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: removing worktree %s of agent %s: %w", repo, id, err)
		}
		return requireRow(res, "worktree %s of agent %s", repo, id)
	})
}

// AcquireLease attaches the agent for l.Holder. It is refused with a
// *LeaseHeldError while another holder's lease is unexpired; an expired one
// is taken over, and the same holder acquiring again just extends it.
func (a *Agents) AcquireLease(ctx context.Context, id ident.AgentID, l *Lease) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var cur agentRow
		if err := tx.NewSelect().Model(&cur).Column("lease_holder", "lease_expires_at", "ended_at").
			Where("id = ?", string(id)).Scan(ctx); err != nil {
			return notFound(err, "agent %s", id)
		}
		if cur.EndedAt != nil {
			return fmt.Errorf("%w: agent %s", ErrEnded, id)
		}
		held := cur.LeaseExpiresAt != nil && *cur.LeaseExpiresAt > ms.Encode(a.clock.Now())
		if held && cur.LeaseHolder != l.Holder {
			return &LeaseHeldError{Holder: cur.LeaseHolder, ExpiresAt: ms.Decode(*cur.LeaseExpiresAt)}
		}
		_, err := tx.NewUpdate().Table("agents").
			Set("mode = ?", string(ModeAttached)).Set("lease_holder = ?", l.Holder).
			Set("lease_expires_at = ?", ms.Encode(l.ExpiresAt)).Where("id = ?", string(id)).Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: attaching agent %s: %w", id, err)
		}
		return nil
	})
}

// RenewLease extends a lease its holder still has on a live agent: the
// heartbeat, and a CLI reconnecting after a restart. It renews a lease that
// has expired but not yet been swept, since its holder is still attached
// (a machine waking from suspend finds every lease expired). A lease that
// has been released, swept or taken over is ErrConflict, in one statement,
// so a late heartbeat can't re-attach an agent the daemon handed back, and
// a sweep acting on an older read loses to it. An ended agent is ErrEnded,
// so the heartbeat learns it ended.
func (a *Agents) RenewLease(ctx context.Context, id ident.AgentID, l *Lease) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("agents").Set("lease_expires_at = ?", ms.Encode(l.ExpiresAt)).
			Where("id = ?", string(id)).Where("ended_at IS NULL").
			Where("mode = ?", string(ModeAttached)).Where("lease_holder = ?", l.Holder).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: renewing lease on agent %s: %w", id, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
		if err := requireLive(ctx, tx, id); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s holds no lease on agent %s", ErrConflict, l.Holder, id)
	})
}

// ReleaseLease hands the agent back to programmatic mode, if holder holds
// its lease, expired or not: detach and the CLI's own hand-back. An agent
// that ended while attached (a person called done from the TUI) can still be
// released.
func (a *Agents) ReleaseLease(ctx context.Context, id ident.AgentID, holder string) error {
	return a.release(ctx, id, holder, nil)
}

// ReleaseExpiredLease is the expiry sweep's ReleaseLease: it releases only
// if the lease is still expired at at, so a heartbeat or re-acquire that
// lands between ExpiredLeases and this call wins, with ErrConflict here.
func (a *Agents) ReleaseExpiredLease(ctx context.Context, id ident.AgentID, holder string, at time.Time) error {
	return a.release(ctx, id, holder, &at)
}

func (a *Agents) release(ctx context.Context, id ident.AgentID, holder string, expiredAt *time.Time) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		q := tx.NewUpdate().Table("agents").
			Set("mode = ?", string(ModeProgrammatic)).Set("lease_holder = ''").Set("lease_expires_at = NULL").
			Where("id = ?", string(id)).Where("mode = ?", string(ModeAttached)).Where("lease_holder = ?", holder)
		if expiredAt != nil {
			q = q.Where("lease_expires_at <= ?", ms.Encode(*expiredAt))
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: releasing lease on agent %s: %w", id, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: %s holds no releasable lease on agent %s", ErrConflict, holder, id)
		}
		return nil
	})
}

// readOne is one in a read transaction of its own, so the agent and its
// worktrees come from one state of the database.
func (a *Agents) readOne(ctx context.Context, where func(*bun.SelectQuery) *bun.SelectQuery) (*Agent, error) {
	var (
		ag *Agent
		// inner is one's own error, already saying what failed.
		inner error
	)
	err := a.db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		ag, inner = a.one(ctx, q, where)
		return inner
	})
	if err != nil && inner == nil {
		// The read transaction itself failed to begin or end.
		return nil, fmt.Errorf("state: reading an agent: %w", err)
	}
	return ag, err
}

// readMany lists the agents where selects, with their worktrees, in one
// read transaction.
func (a *Agents) readMany(ctx context.Context, what string, where func(*bun.SelectQuery) *bun.SelectQuery) ([]*Agent, error) {
	var out []*Agent
	err := a.db.Read(ctx, func(ctx context.Context, q sqlitex.Q) error {
		var rows []agentRow
		if err := q.NewSelect().Model(&rows).Relation("Run").Apply(where).Scan(ctx); err != nil {
			return err
		}
		var err error
		out, err = withWorktrees(ctx, q, rows)
		return err
	})
	if err != nil {
		// Here, not in the transaction: beginning it can fail too.
		return nil, fmt.Errorf("state: %s: %w", what, err)
	}
	return out, nil
}

func (a *Agents) one(ctx context.Context, q sqlitex.Q, where func(*bun.SelectQuery) *bun.SelectQuery) (*Agent, error) {
	var row agentRow
	if err := q.NewSelect().Model(&row).Relation("Run").Apply(where).Limit(1).Scan(ctx); err != nil {
		return nil, notFound(err, "agent")
	}
	agents, err := withWorktrees(ctx, q, []agentRow{row})
	if err != nil {
		return nil, err
	}
	return agents[0], nil
}

// withWorktrees converts rows and loads all their worktrees in one query.
func withWorktrees(ctx context.Context, q sqlitex.Q, rows []agentRow) ([]*Agent, error) {
	out := make([]*Agent, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	byID := make(map[string]*Agent, len(rows))
	ids := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].agent()
		byID[rows[i].ID] = out[i]
		ids[i] = rows[i].ID
	}
	var wts []worktreeRow
	err := q.NewSelect().Model(&wts).Where("agent_id IN (?)", bun.List(ids)).
		OrderExpr("agent_id, is_primary DESC, repo").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("state: loading worktrees: %w", err)
	}
	for _, w := range wts {
		ag := byID[w.AgentID]
		ag.Worktrees = append(ag.Worktrees, Worktree{Repo: w.Repo, Path: w.Path, Branch: w.Branch, Primary: w.IsPrimary})
	}
	return out, nil
}

func (a *Agents) updateLive(ctx context.Context, id ident.AgentID, set func(*bun.UpdateQuery) *bun.UpdateQuery) error {
	return a.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		res, err := tx.NewUpdate().Table("agents").Apply(set).
			Where("id = ?", string(id)).Where("ended_at IS NULL").Exec(ctx)
		if err != nil {
			return fmt.Errorf("state: updating agent %s: %w", id, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// Read in the same transaction, so the reason given is why
			// this write matched nothing.
			return requireLive(ctx, tx, id)
		}
		return nil
	})
}

// requireLive is ErrNotFound for an agent that doesn't exist and ErrEnded
// for one that has ended: why a write to a live agent matched no row.
func requireLive(ctx context.Context, q sqlitex.Q, id ident.AgentID) error {
	var cur agentRow
	if err := q.NewSelect().Model(&cur).Column("ended_at").Where("id = ?", string(id)).Scan(ctx); err != nil {
		return notFound(err, "agent %s", id)
	}
	if cur.EndedAt != nil {
		return fmt.Errorf("%w: agent %s", ErrEnded, id)
	}
	return nil
}

func insertWorktree(ctx context.Context, q sqlitex.Q, id ident.AgentID, w *Worktree) error {
	row := &worktreeRow{AgentID: string(id), Repo: w.Repo, Path: w.Path, Branch: w.Branch, IsPrimary: w.Primary}
	if _, err := q.NewInsert().Model(row).Exec(ctx); err != nil {
		if sqlitex.IsUniqueViolation(err) {
			return fmt.Errorf("%w: worktree %s (%s) for agent %s: %w", ErrConflict, w.Repo, w.Path, id, err)
		}
		return fmt.Errorf("state: adding worktree %s for agent %s: %w", w.Repo, id, err)
	}
	return recordWorktreeBranch(ctx, q, id, w.Repo, w.Branch)
}

// recordWorktreeBranch records the branch agent id's worktree of repo is on
// as its ticket's: every write of a worktree's branch goes through here, so
// ticket_branches learns of a branch where agent_worktrees does.
func recordWorktreeBranch(ctx context.Context, q sqlitex.Q, id ident.AgentID, repo, branch string) error {
	if branch == "" {
		return nil
	}
	var ticket string
	if err := q.NewSelect().Table("agents").Column("ticket_id").Where("id = ?", string(id)).Scan(ctx, &ticket); err != nil {
		return notFound(err, "agent %s", id)
	}
	return recordTicketBranch(ctx, q, ident.TicketID(ticket), repo, branch, HowWorktree)
}

func insertStateChange(ctx context.Context, q sqlitex.Q, row *stateChangeRow) error {
	if _, err := q.NewInsert().Model(row).Exec(ctx); err != nil {
		return fmt.Errorf("state: recording state change of agent %s: %w", row.AgentID, err)
	}
	return nil
}

// notFound turns sql.ErrNoRows into ErrNotFound, naming what was missing.
func notFound(err error, format string, args ...any) error {
	what := fmt.Sprintf(format, args...)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return fmt.Errorf("state: reading %s: %w", what, err)
}

func requireRow(res sql.Result, format string, args ...any) error {
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, args...))
	}
	return nil
}
