package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Effects is what a workflow transition asks slop-bot to carry out after
// ticketing has accepted it. Every method is called at least once and must
// be idempotent.
type Effects interface {
	// WorkflowEffect carries out one chart effect (other than cancelling
	// children, which teamflow does through the chart itself). children is
	// the epic's open children from before a cancel.
	WorkflowEffect(ctx context.Context, ticket ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, effect tickets.Effect, children []ident.TicketID) error
	// DeliverWorkflowMessage delivers one hand-over or outbox message saved
	// on the workflow row.
	DeliverWorkflowMessage(ctx context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error
}

// UserNotifier is optionally implemented by Effects to tell the user a
// workflow change stopped (a permanent refusal, or a stale journal entry).
type UserNotifier interface {
	TellUser(ctx context.Context, ticket ident.TicketID, text string) error
}

// Options configures an Engine.
type Options struct {
	Tickets  tickets.TicketingSystem
	Journal  *state.WorkflowJournal
	Sessions *state.WorkflowSessions
	Effects  Effects
	// Machine is this slop-bot host's machine id. When set, a ticket the
	// user's other machine has claimed is left alone: only the host that
	// has the ticket acts on its workflow effects and messages.
	Machine ident.MachineID
	Logger  *slog.Logger
}

// Engine sends workflow changes to ticketing with a durable journal of the
// calls, effects and messages slop-bot still owes.
type Engine struct {
	tickets  tickets.TicketingSystem
	journal  *state.WorkflowJournal
	sessions *state.WorkflowSessions
	effects  Effects
	machine  ident.MachineID
	logger   *slog.Logger
	locks    sync.Map // ticket id -> *ticketLock
	deferred sync.Map // ticket id -> retry once the lock is free
}

type ticketLock struct {
	token chan struct{}
}

func newTicketLock() *ticketLock {
	l := &ticketLock{token: make(chan struct{}, 1)}
	l.token <- struct{}{}
	return l
}

func (l *ticketLock) lock(ctx context.Context) error {
	select {
	case <-l.token:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *ticketLock) tryLock() bool {
	select {
	case <-l.token:
		return true
	default:
		return false
	}
}

func (l *ticketLock) unlock() { l.token <- struct{}{} }

// New builds an Engine over tickets.
func New(o Options) *Engine {
	return &Engine{
		tickets: o.Tickets, journal: o.Journal,
		sessions: o.Sessions, effects: o.Effects, machine: o.Machine, logger: o.Logger,
	}
}

// SetEffects wires the effect/message handler after the manager exists.
func (m *Engine) SetEffects(e Effects) {
	if m == nil {
		return
	}
	m.effects = e
}

func (m *Engine) lockTicket(ctx context.Context, id ident.TicketID) (func(), error) {
	v, _ := m.locks.LoadOrStore(id, newTicketLock())
	l := v.(*ticketLock)
	if err := l.lock(ctx); err != nil {
		return nil, err
	}
	return func() {
		l.unlock()
		m.retryDeferred(id)
	}, nil
}

func (m *Engine) tryLockTicket(id ident.TicketID) (func(), bool) {
	v, _ := m.locks.LoadOrStore(id, newTicketLock())
	l := v.(*ticketLock)
	if !l.tryLock() {
		return nil, false
	}
	return func() {
		l.unlock()
		m.retryDeferred(id)
	}, true
}

func (m *Engine) deferRetry(id ident.TicketID) {
	m.deferred.Store(id, struct{}{})
}

func (m *Engine) retryDeferred(id ident.TicketID) {
	if _, ok := m.deferred.LoadAndDelete(id); !ok {
		return
	}
	m.RetryTicket(context.Background(), id)
}

// owns reports whether this host may act on the ticket's workflow. A ticket
// claimed by another machine is that machine's work. When no Machine is
// configured (tests, single-host mode) the engine acts for every ticket.
// An unclaimed ticket may still be changed, but only a host that already
// holds the claim delivers its messages and carries out its effects.
func (m *Engine) owns(ctx context.Context, id ident.TicketID, forChange bool) (bool, error) {
	if m.machine == "" || m.tickets == nil {
		return true, nil
	}
	t, err := m.tickets.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if t.ClaimedBy == m.machine {
		return true, nil
	}
	if forChange && t.ClaimedBy == "" {
		return true, nil
	}
	return false, nil
}

const (
	roleLead   = "lead"
	roleDev    = "dev"
	roleReview = "review"
)

type principalRecord struct {
	Kind   int            `json:"kind"`
	Agent  ident.AgentID  `json:"agent,omitempty"`
	Ticket ident.TicketID `json:"ticket,omitempty"`
}

var errEntryEnded = errors.New("workflow journal entry ended")

type journalMeta struct {
	OpenChildren []ident.TicketID `json:"open_children,omitempty"`
	FromStage    tickets.Stage    `json:"from_stage,omitempty"`
	TargetStage  tickets.Stage    `json:"target_stage,omitempty"`
	Effects      []string         `json:"effects,omitempty"`
	// Remote records that this host did not own the ticket when the change
	// was made: it may move the stage for the user/system, but the owning
	// host carries out the effects and messages.
	Remote bool `json:"remote,omitempty"`
}

func encodePrincipal(p ident.Principal) (string, error) {
	b, err := json.Marshal(principalRecord{Kind: int(p.Kind), Agent: p.Agent, Ticket: p.Ticket})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodePrincipal(s string) (ident.Principal, error) {
	var r principalRecord
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return ident.Principal{}, err
	}
	return ident.Principal{Kind: ident.PrincipalKind(r.Kind), Agent: r.Agent, Ticket: r.Ticket}, nil
}

func encodeChange(ch *tickets.WorkflowChange) (string, error) {
	if ch == nil || ch.Event == nil {
		return "", fmt.Errorf("%w: workflow change is required", tickets.ErrInvalid)
	}
	b, err := protojson.Marshal(api.EncodeWorkflowChange(ch))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeChange(s string) (*tickets.WorkflowChange, error) {
	var p pb.WorkflowChange
	if err := protojson.Unmarshal([]byte(s), &p); err != nil {
		return nil, err
	}
	ch := api.DecodeWorkflowChange(&p)
	if ch == nil || ch.Event == nil {
		return nil, fmt.Errorf("%w: stored workflow change has no event", tickets.ErrInvalid)
	}
	return ch, nil
}

// terminalAlreadySatisfied reports that the event asks for the stage the
// row is already in: a repeated mark_done or cancel from the user is a no-op,
// not a refusal.
func terminalAlreadySatisfied(stage tickets.Stage, ev tickets.WorkflowEvent) bool {
	switch ev.(type) {
	case tickets.WorkflowMarkDone:
		return stage == tickets.StageDone
	case tickets.WorkflowCancel:
		return stage == tickets.StageCancelled
	}
	return false
}

func newRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Change sends one workflow event to ticketing with a durable journal entry.
// The ticketing workflow row stays the only source of stage/workers/approved
// commits; the journal only remembers what slop-bot still owes: the call
// itself (retried with the same request id so ticketing replays its stored
// effects instead of moving the stage again), the effects, and the message.
func (m *Engine) Change(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	if m == nil || m.tickets == nil {
		return nil, errors.New("teamflow: no ticketing system")
	}
	if !crossHostChange(by, ch, id) {
		if err := m.checkOwnership(ctx, id, true); err != nil {
			return nil, err
		}
	}
	if m.journal == nil {
		return m.tickets.ChangeWorkflow(ctx, by, id, ch)
	}
	unlock, err := m.lockTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	changeJSON, err := encodeChange(ch)
	if err != nil {
		return nil, err
	}
	principalJSON, err := encodePrincipal(by)
	if err != nil {
		return nil, err
	}
	meta, done, err := m.metaForChange(ctx, id, ch)
	if err != nil {
		return nil, err
	}
	if done != nil {
		return done, nil
	}
	owned, err := m.owns(ctx, id, false)
	if err != nil {
		return nil, err
	}
	meta.Remote = !owned
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	reqID, err := newRequestID()
	if err != nil {
		return nil, err
	}
	entry := &state.WorkflowJournalEntry{
		RequestID: reqID, TicketID: id, Principal: principalJSON, Change: changeJSON,
		State: state.WorkflowPending, Meta: metaJSON,
	}
	if err := m.journal.Put(ctx, entry); err != nil {
		return nil, err
	}
	return m.runEntry(ctx, entry)
}

// crossHostChange reports a change the user or the system may make from any
// host: only an agent is tied to the machine that holds the ticket's claim.
func crossHostChange(by ident.Principal, ch *tickets.WorkflowChange, id ident.TicketID) bool {
	if ch == nil || ch.Event == nil {
		return false
	}
	if by.Kind == ident.Agent && by.Ticket != "" && by.Ticket != id {
		// An agent bound to another ticket (the epic's lead closing its
		// child) may act from its own host: the chart decides, and effects
		// stay with the host that holds the ticket.
		return true
	}
	if by.Kind != ident.User {
		return false
	}
	return ch.Event.Caller().Kind != tickets.ActorAgent
}

func (m *Engine) checkOwnership(ctx context.Context, id ident.TicketID, forChange bool) error {
	ok, err := m.owns(ctx, id, forChange)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: ticket %s is claimed by another machine", tickets.ErrClaimed, id)
	}
	return nil
}

func (m *Engine) metaForChange(ctx context.Context, id ident.TicketID, ch *tickets.WorkflowChange) (journalMeta, *tickets.WorkflowResult, error) {
	meta := journalMeta{}
	old, err := m.tickets.GetWorkflow(ctx, id)
	if err != nil || old == nil {
		return meta, nil, nil
	}
	if terminalAlreadySatisfied(old.Stage, ch.Event) {
		return meta, &tickets.WorkflowResult{Workflow: old}, nil
	}
	meta.OpenChildren = append([]ident.TicketID(nil), old.Ctx.OpenChildren...)
	meta.FromStage = old.Stage
	if step, sErr := tickets.StepWorkflow(old.Ctx.Kind, old.Stage, &old.Ctx, ch.Event); sErr == nil {
		meta.TargetStage = step.Stage
		meta.Effects = effectNames(step.Effects)
	}
	return meta, nil, nil
}

// Resume retries every journal entry slop-bot still owes (including a close
// or cancel held back while the ticket was in discussion) and reconciles
// slop-bot's journal with the ticketing workflow rows: role sessions and
// undelivered messages are rebuilt from the rows themselves, reading them
// without touching their workers or approved commits.
func (m *Engine) Resume(ctx context.Context) error {
	if m == nil {
		return nil
	}
	pending, err := m.resumeJournal(ctx)
	if err != nil {
		return err
	}
	m.reconcileRows(ctx, pending)
	return nil
}

func (m *Engine) resumeJournal(ctx context.Context) (map[ident.TicketID]bool, error) {
	pending := make(map[ident.TicketID]bool)
	if m.journal == nil {
		return pending, nil
	}
	entries, err := m.journal.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		unlock, ok := m.tryLockTicket(ident.TicketID(e.TicketID))
		if !ok {
			if m.logger != nil {
				m.logger.Debug("workflow: journal entry's call still in flight", "ticket", e.TicketID, "request_id", e.RequestID)
			}
			pending[ident.TicketID(e.TicketID)] = true
			m.deferRetry(ident.TicketID(e.TicketID))
			continue
		}
		_, rErr := m.runEntry(ctx, e)
		unlock()
		if rErr != nil {
			if m.entryHoldsMessages(context.WithoutCancel(ctx), e.RequestID) {
				pending[ident.TicketID(e.TicketID)] = true
			}
			if m.logger != nil {
				m.logger.Debug("workflow: journal entry still pending", "ticket", e.TicketID, "request_id", e.RequestID, "err", rErr)
			}
		}
	}
	return pending, nil
}

func (m *Engine) reconcileRows(ctx context.Context, pending map[ident.TicketID]bool) {
	if m.tickets == nil {
		return
	}
	rows, err := m.tickets.ListWorkflows(ctx, false)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: listing workflow rows to reconcile", "err", err)
		}
		return
	}
	for _, wf := range rows {
		if pending[wf.Ticket] {
			continue
		}
		m.reconcileTicket(ctx, wf.Ticket)
	}
	for _, wf := range rows {
		if pending[wf.Ticket] {
			continue
		}
		m.reconcileChildOfOwnEpic(ctx, wf.Ticket)
	}
}

// reconcileChildOfOwnEpic delivers what a ticket another host works has for
// its lead on this one. A ticket of this host's own had all its messages
// delivered by reconcileTicket. The row is read again under the ticket's
// lock, as the list may be older than a delivery.
func (m *Engine) reconcileChildOfOwnEpic(ctx context.Context, id ident.TicketID) {
	if own, err := m.owns(ctx, id, false); err != nil || own {
		return
	}
	unlock, err := m.lockTicket(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	wf, err := m.Of(ctx, id)
	if err != nil {
		m.logDebug("workflow: reading a child's row", "ticket", id, "err", err)
		return
	}
	m.deliverChildLeadMessages(ctx, wf)
}

// WorkflowMessageRole lets the engine send a task's lead-addressed messages
// from the host that owns its epic.
type WorkflowMessageRole interface {
	WorkflowMessageRole(wf *tickets.Workflow, msg tickets.WorkflowMessage) string
}

func (m *Engine) deliverChildLeadMessages(ctx context.Context, wf *tickets.Workflow) {
	if wf == nil || wf.Ctx.Kind != tickets.WorkflowTask || wf.Ctx.Lead == "" {
		return
	}
	parent := tickets.WorkflowParent(wf)
	if parent == "" {
		return
	}
	owned, err := m.owns(ctx, parent, false)
	if err != nil || !owned {
		return
	}
	if err := m.deliverLeadMessages(ctx, wf); err != nil {
		m.logDebug("workflow: child lead message still undelivered", "ticket", wf.Ticket, "err", err)
	}
}

func (m *Engine) deliverLeadMessages(ctx context.Context, wf *tickets.Workflow) error {
	matcher, ok := m.effects.(WorkflowMessageRole)
	if !ok {
		return nil
	}
	delivered := wf.DeliveredMessageID
	for _, msg := range wf.Messages {
		if msg.ID > 0 && delivered >= msg.ID {
			continue
		}
		if msg.ID > 0 && delivered < msg.ID-1 {
			// An earlier message belongs to the host that holds the ticket.
			return nil
		}
		if matcher.WorkflowMessageRole(wf, msg) != briefing.RoleLead {
			return nil
		}
		if err := m.deliverMessage(ctx, wf, msg); err != nil {
			return err
		}
		if msg.ID > 0 {
			delivered = msg.ID
		}
	}
	return nil
}

func (m *Engine) reconcileTicket(ctx context.Context, id ident.TicketID) {
	ok, err := m.owns(ctx, id, false)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: checking the ticket's claim to reconcile", "ticket", id, "err", err)
		}
		return
	}
	if !ok {
		return
	}
	wf, err := m.Of(ctx, id)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: reading a workflow row to reconcile", "ticket", id, "err", err)
		}
		return
	}
	if wf == nil {
		return
	}
	m.syncSessions(ctx, wf)
	if err := m.reconcileEffects(ctx, wf); err != nil {
		m.logDebug("workflow: filling effect from the workflow row", "ticket", id, "err", err)
	}
	if err := m.deliverMessages(ctx, wf); err != nil && m.logger != nil {
		m.logger.Debug("workflow: message still undelivered", "ticket", id, "err", err)
	}
}

// Of is ticket id's workflow row, or nil when ticket id isn't in the
// workflow: its row lives in ticketing and absence is not an error.
func (m *Engine) Of(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	if m == nil || m.tickets == nil || id == "" {
		return nil, nil
	}
	wf, err := m.tickets.GetWorkflow(ctx, id)
	if errors.Is(err, tickets.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return wf, nil
}

// holdsMessages reports whether an unfinished journal entry must keep the
// ticket's messages held back: an entry waiting for the user's decision (a
// ticket in discussion), or one whose effects are part-way done. A plain
// pending entry changed nothing on the row, so the row's messages can still go.
func holdsMessages(e *state.WorkflowJournalEntry) bool {
	if e == nil {
		return false
	}
	if e.State == state.WorkflowWaiting {
		return true
	}
	return e.State == state.WorkflowEffects && e.Applied > 0
}

func (m *Engine) entryHoldsMessages(ctx context.Context, requestID string) bool {
	if m == nil || m.journal == nil {
		return false
	}
	e, err := m.journal.Get(ctx, requestID)
	if err != nil {
		return false
	}
	return holdsMessages(e)
}

func (m *Engine) retryEntries(ctx context.Context, entries []*state.WorkflowJournalEntry) bool {
	pending := false
	for _, e := range entries {
		if _, rErr := m.runEntry(ctx, e); rErr != nil {
			if m.entryHoldsMessages(context.WithoutCancel(ctx), e.RequestID) {
				pending = true
			}
			m.tellLostCancellation(ctx, e.TicketID, rErr)
			m.logDebug("workflow: journal entry still pending", "request_id", e.RequestID, "err", rErr)
		}
	}
	return pending
}

// tellLostCancellation tells the user of a change sent again that the tickets
// waiting on its ticket now refuse: whoever asked for it is no longer there
// to answer, and the entry is gone.
func (m *Engine) tellLostCancellation(ctx context.Context, id ident.TicketID, err error) {
	if errors.Is(err, tickets.ErrNeedsDependentsDecision) || errors.Is(err, tickets.ErrCycle) {
		m.tellUser(ctx, id, fmt.Sprintf("Ticket %s was not cancelled, and it won't be tried again. Cancel it again if you still want to: %v", id, err))
	}
}

func (m *Engine) retryChildOnParentHost(ctx context.Context, id ident.TicketID) {
	rows, err := m.tickets.ListWorkflows(ctx, false)
	if err != nil {
		return
	}
	for _, rwf := range rows {
		if rwf.Ticket == id {
			m.deliverChildLeadMessages(ctx, rwf)
			return
		}
	}
}

// RetryTicket retries the journal entries for one ticket. It is called when
// a ticket event arrives, so a close/cancel refused while the ticket was in
// discussion runs once the person resolves the discussion.
func (m *Engine) RetryTicket(ctx context.Context, id ident.TicketID) {
	if m == nil || m.journal == nil {
		return
	}
	unlock, ok := m.tryLockTicket(id)
	if !ok {
		m.deferRetry(id)
		// The holder may have let go before the note was there to see. Look
		// again: letting go of the lock runs what is noted.
		if free, ok := m.tryLockTicket(id); ok {
			free()
		}
		return
	}
	defer unlock()
	entries, err := m.journal.ForTicket(ctx, id)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: reading pending journal entries", "ticket", id, "err", err)
		}
		return
	}
	if m.retryEntries(ctx, entries) {
		return
	}
	owned, err := m.owns(ctx, id, false)
	if err != nil || !owned {
		m.retryChildOnParentHost(ctx, id)
		return
	}
	wf, err := m.Of(ctx, id)
	if err != nil || wf == nil {
		return
	}
	m.syncSessions(ctx, wf)
	if err := m.reconcileEffects(ctx, wf); err != nil {
		m.logDebug("workflow: filling effect from the workflow row", "ticket", id, "err", err)
	}
	if err := m.deliverMessages(ctx, wf); err != nil {
		m.logDebug("workflow: message still undelivered", "ticket", id, "err", err)
	}
}

func (m *Engine) logDebug(msg string, args ...any) {
	if m.logger != nil {
		m.logger.Debug(msg, args...)
	}
}

// Workflow event dispatch: the branches mirror the chart and read as one list.
//
//gocognit:ignore
func (m *Engine) runEntry(ctx context.Context, entry *state.WorkflowJournalEntry) (*tickets.WorkflowResult, error) {
	switch entry.State {
	case state.WorkflowPending, state.WorkflowWaiting, state.WorkflowEffects:
	default:
		stateErr := fmt.Errorf("teamflow: unknown journal state %q", entry.State)
		if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
			return nil, errors.Join(stateErr, dErr)
		}
		return nil, stateErr
	}
	// Another caller may have finished this entry between listing it and
	// taking the ticket lock, so read it again under the lock.
	fresh, err := m.journal.Get(ctx, entry.RequestID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entry = fresh
	ch, err := decodeChange(entry.Change)
	if err != nil {
		if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
			return nil, errors.Join(err, dErr)
		}
		return nil, err
	}
	by, pErr := decodePrincipal(entry.Principal)
	if pErr != nil {
		if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
			return nil, errors.Join(pErr, dErr)
		}
		return nil, pErr
	}
	switch entry.State {
	case state.WorkflowPending, state.WorkflowWaiting:
		if !crossHostChange(by, ch, ident.TicketID(entry.TicketID)) {
			if ok, oErr := m.owns(ctx, ident.TicketID(entry.TicketID), true); oErr != nil {
				return nil, oErr
			} else if !ok {
				return nil, fmt.Errorf("%w: ticket %s is claimed by another machine", tickets.ErrClaimed, entry.TicketID)
			}
		}
		return m.runPending(ctx, entry, ch)
	case state.WorkflowEffects:
		return m.runEffects(ctx, entry, ch)
	}
	return nil, nil
}

func (m *Engine) runPending(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	by, err := decodePrincipal(entry.Principal)
	if err != nil {
		if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
			return nil, errors.Join(err, dErr)
		}
		return nil, err
	}
	res, err := m.tickets.ChangeWorkflow(tickets.WithRequestID(ctx, entry.RequestID), by, entry.TicketID, ch)
	if err != nil {
		if res, ok, rErr := m.recoverApplied(ctx, entry, ch, err); ok {
			if res != nil && isPermanentRefusal(err) {
				m.tellUser(ctx, entry.TicketID, fmt.Sprintf("Ticket %s: the ticket system refused the workflow change permanently, so it will not be retried: %v", entry.TicketID, err))
				return res, errors.Join(err, rErr)
			}
			return res, rErr
		}
		return nil, m.handleChangeError(ctx, entry, err)
	}
	entry.State = state.WorkflowEffects
	entry.Effects = effectNames(res.Effects)
	entry.Applied = 0
	entry.WaitReason = ""
	if err := m.journal.Save(ctx, entry); err != nil {
		return nil, err
	}
	if err := m.applyEntry(ctx, entry, ch, res.Workflow); err != nil {
		return nil, err
	}
	return res, nil
}

// recoverApplied handles a refused replay after ticketing already applied the
// transition (for example a server that forgot the request id): the row is
// already at the stage the chart predicted, so apply the predicted effects
// instead of dropping what slop-bot still owes. If the row moved somewhere
// unexpected, keep the entry waiting rather than delete owed effects.
func (m *Engine) recoverApplied(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange, cause error) (*tickets.WorkflowResult, bool, error) {
	if !errors.Is(cause, tickets.ErrWorkflowRefused) && !isPermanentRefusal(cause) || m.journal == nil || m.tickets == nil {
		return nil, false, nil
	}
	wf, err := m.tickets.GetWorkflow(ctx, entry.TicketID)
	if err != nil || wf == nil {
		return nil, false, nil
	}
	meta, metaErr := readJournalMeta(entry.RequestID, entry.Meta)
	if metaErr != nil {
		return nil, true, metaErr
	}
	if meta.FromStage == "" {
		return nil, false, nil
	}
	return m.recoverStage(ctx, entry, ch, wf, meta, cause)
}

func readJournalMeta(requestID string, raw []byte) (journalMeta, error) {
	meta := journalMeta{}
	if len(raw) == 0 {
		return meta, nil
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return meta, fmt.Errorf("teamflow: reading journal meta for %s: %w", requestID, err)
	}
	return meta, nil
}

func (m *Engine) recoverStage(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange, wf *tickets.Workflow, meta journalMeta, cause error) (*tickets.WorkflowResult, bool, error) {
	if wf.Stage == meta.TargetStage && (meta.TargetStage != meta.FromStage || len(meta.Effects) > 0) {
		entry.State = state.WorkflowEffects
		entry.Effects = append([]string(nil), meta.Effects...)
		entry.Applied = 0
		entry.WaitReason = ""
		if err := m.journal.Save(ctx, entry); err != nil {
			return nil, true, err
		}
		if err := m.applyEntry(ctx, entry, ch, wf); err != nil {
			return nil, true, err
		}
		return &tickets.WorkflowResult{Workflow: wf}, true, nil
	}
	if wf.Stage != meta.FromStage {
		m.tellUser(ctx, entry.TicketID, fmt.Sprintf("Ticket %s moved from %s to %s while a workflow change was in flight; its effects were not applied. Please check the ticket.", entry.TicketID, meta.FromStage, wf.Stage))
		moved := fmt.Errorf("teamflow: replay refused after stage moved from %s to %s: %w", meta.FromStage, wf.Stage, cause)
		if err := m.journal.Delete(ctx, entry.RequestID); err != nil {
			return nil, true, errors.Join(moved, err)
		}
		return nil, true, moved
	}
	return nil, false, nil
}

func (m *Engine) handleChangeError(ctx context.Context, entry *state.WorkflowJournalEntry, err error) error {
	if isDiscussionWait(err) {
		entry.State = state.WorkflowWaiting
		entry.WaitReason = "waiting for the user's decision"
		if sErr := m.journal.Save(ctx, entry); sErr != nil {
			return errors.Join(err, sErr)
		}
		return err
	}
	if !keepsPending(err) {
		if isPermanentRefusal(err) {
			m.tellUser(ctx, entry.TicketID, fmt.Sprintf("Ticket %s: the ticket system refused the workflow change permanently, so it will not be retried: %v", entry.TicketID, err))
		}
		if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
			return errors.Join(err, dErr)
		}
	}
	return err
}

// isPermanentRefusal is a change ticketing will never accept as it stands,
// unlike ErrOutcomeUnknown where the write may yet have happened.
func isPermanentRefusal(err error) bool {
	return errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrNotPermitted)
}

func (m *Engine) tellUser(ctx context.Context, ticket ident.TicketID, text string) {
	n, ok := m.effects.(UserNotifier)
	if !ok {
		return
	}
	if err := n.TellUser(ctx, ticket, text); err != nil && m.logger != nil {
		m.logger.Warn("workflow: telling the user", "ticket", ticket, "err", err)
	}
}

func (m *Engine) runEffects(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	wf, err := m.tickets.GetWorkflow(ctx, entry.TicketID)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			if dErr := m.journal.Delete(ctx, entry.RequestID); dErr != nil {
				return nil, errors.Join(err, dErr)
			}
		}
		return nil, err
	}
	if err := m.applyEntry(ctx, entry, ch, wf); err != nil {
		return nil, err
	}
	return &tickets.WorkflowResult{Workflow: wf}, nil
}

func (m *Engine) applyEntry(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange, wf *tickets.Workflow) error {
	meta, err := readJournalMeta(entry.RequestID, entry.Meta)
	if err != nil {
		return err
	}
	if err := m.applyEffects(ctx, entry, ch.Event, wf, meta); err != nil {
		if errors.Is(err, errEntryEnded) {
			return nil
		}
		return err
	}
	if meta.Remote {
		// The owning host records what it carries out on the workflow row
		// itself; this host only records the stage move it made for the user.
		return m.journal.Delete(ctx, entry.RequestID)
	}
	if err := m.deliverMessages(ctx, wf); err != nil {
		if errors.Is(err, tickets.ErrClaimed) {
			// The claim moved while a message was being delivered; the new
			// host will finish from the row, so end this host's entry.
			if err := m.endClaimedEntry(ctx, entry, ch.Event, wf, meta); errors.Is(err, errEntryEnded) {
				return nil
			} else {
				return err
			}
		}
		if errors.Is(err, state.ErrNotFound) {
			// The recipient agent is on another host: leave the row's
			// message undelivered for that host, and keep this entry for a
			// later retry rather than failing the stage move.
			return nil
		}
		return err
	}
	m.syncSessions(ctx, wf)
	return m.journal.Delete(ctx, entry.RequestID)
}

func (m *Engine) applyEffects(ctx context.Context, entry *state.WorkflowJournalEntry, ev tickets.WorkflowEvent, wf *tickets.Workflow, meta journalMeta) error {
	if !meta.Remote {
		if err := m.recordAppliedProgress(ctx, entry, ev, wf, meta); err != nil {
			return err
		}
	}
	for i := entry.Applied; i < len(entry.Effects); i++ {
		if err := m.applyEffectAt(ctx, entry, ev, wf, meta, i); err != nil {
			return err
		}
	}
	return nil
}

// recordAppliedProgress retries the row update for effects the journal says
// this host already carried out, after a transient ticketing failure left
// their keys off the workflow row.
func (m *Engine) recordAppliedProgress(ctx context.Context, entry *state.WorkflowJournalEntry, ev tickets.WorkflowEvent, wf *tickets.Workflow, meta journalMeta) error {
	for i := 0; i < entry.Applied && i < len(entry.Effects); i++ {
		key := effectKey(ev, wf, tickets.Effect(entry.Effects[i]))
		if key == "" || hasAppliedEffect(wf, key) {
			continue
		}
		if err := m.recordProgress(ctx, wf, tickets.WorkflowProgress{AppliedEffects: []string{key}}); err != nil {
			if errors.Is(err, tickets.ErrClaimed) {
				return m.endClaimedEntry(ctx, entry, ev, wf, meta)
			}
			return err
		}
	}
	return nil
}

func (m *Engine) applyEffectAt(ctx context.Context, entry *state.WorkflowJournalEntry, ev tickets.WorkflowEvent, wf *tickets.Workflow, meta journalMeta, i int) error {
	effect := tickets.Effect(entry.Effects[i])
	if err := m.applyEffectStep(ctx, entry, i+1, func() error {
		return m.applyEffect(ctx, entry.TicketID, ev, wf, effect, meta)
	}); err != nil {
		return err
	}
	if meta.Remote {
		return nil
	}
	key := effectKey(ev, wf, effect)
	if key == "" {
		return nil
	}
	if kErr := m.recordProgress(ctx, wf, tickets.WorkflowProgress{AppliedEffects: []string{key}}); kErr != nil {
		if errors.Is(kErr, tickets.ErrClaimed) {
			// The claim moved while the effect ran; the new host will
			// finish from the row, so end this host's entry.
			return m.endClaimedEntry(ctx, entry, ev, wf, meta)
		}
		return kErr
	}
	return nil
}

// endClaimedEntry carries out any stop_live_agents still owed before ending
// an entry whose ticket claim moved: those agents run on this host, which
// the new owner cannot stop, while the new owner finishes the row's rest.
func (m *Engine) endClaimedEntry(ctx context.Context, entry *state.WorkflowJournalEntry, ev tickets.WorkflowEvent, wf *tickets.Workflow, meta journalMeta) error {
	for i := entry.Applied; i < len(entry.Effects); i++ {
		if tickets.Effect(entry.Effects[i]) != tickets.EffectStopLiveAgents {
			continue
		}
		if err := m.applyEffectStep(ctx, entry, i+1, func() error {
			return m.applyEffect(ctx, entry.TicketID, ev, wf, tickets.EffectStopLiveAgents, meta)
		}); err != nil {
			return err
		}
	}
	if err := m.journal.Delete(ctx, entry.RequestID); err != nil {
		return err
	}
	return errEntryEnded
}

// applyEffectStep carries out one effect and records its applied count in
// the journal, keeping the entry pending if the effect fails.
func (m *Engine) applyEffectStep(ctx context.Context, entry *state.WorkflowJournalEntry, applied int, apply func() error) error {
	if err := apply(); err != nil {
		if sErr := m.journal.Save(ctx, entry); sErr != nil {
			return errors.Join(err, sErr)
		}
		return err
	}
	entry.Applied = applied
	return m.journal.Save(ctx, entry)
}

func (m *Engine) applyEffect(ctx context.Context, ticket ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, effect tickets.Effect, meta journalMeta) error {
	if effect == tickets.EffectCancelChildren {
		return m.cancelChildren(ctx, meta.OpenChildren)
	}
	if meta.Remote {
		// The owning host works this out from the workflow row when it
		// hears of the change through RetryTicket.
		return nil
	}
	if m.effects == nil {
		return nil
	}
	return m.effects.WorkflowEffect(ctx, ticket, ev, wf, effect, meta.OpenChildren)
}

func effectKey(ev tickets.WorkflowEvent, wf *tickets.Workflow, effect tickets.Effect) string {
	switch effect {
	case tickets.EffectStopLiveAgents:
		return stopKey(wf)
	case tickets.EffectTellUserMergedWithoutReview:
		if wf == nil {
			return ""
		}
		return mergedWithoutReviewKey(wf.Ticket)
	case tickets.EffectTellOwnerPRClosed:
		if closed, ok := ev.(tickets.WorkflowPRClosed); ok {
			return prClosedKey(closed.PR)
		}
		return prClosedKey("")
	}
	return ""
}

type rowEffect struct {
	effect tickets.Effect
	event  tickets.WorkflowEvent
	key    string
}

func stopKey(wf *tickets.Workflow) string {
	if wf == nil {
		return "stop_live_agents"
	}
	return fmt.Sprintf("stop_live_agents:%d", wf.UpdatedAt.UTC().UnixMilli())
}

func mergedWithoutReviewKey(ticket ident.TicketID) string {
	return "tell_user_merged_without_review:" + string(ticket)
}

func prClosedKey(pr string) string { return "tell_owner_pr_closed:" + pr }

// rowEffects maps what the workflow row says still needs doing to the
// effects chart emits for it. The owning host runs these when it hears of a
// change made on another host.
func rowEffects(wf *tickets.Workflow) []rowEffect {
	if wf == nil {
		return nil
	}
	sys := tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}}
	var out []rowEffect
	if wf.Stage == tickets.StageDone {
		out = append(out, rowEffect{effect: tickets.EffectStopLiveAgents, event: tickets.WorkflowMarkDone{WorkflowEventBase: sys}, key: stopKey(wf)})
	}
	if wf.Stage == tickets.StageCancelled {
		out = append(out, rowEffect{effect: tickets.EffectStopLiveAgents, event: tickets.WorkflowCancel{WorkflowEventBase: sys}, key: stopKey(wf)})
	}
	if wf.Ctx.MergedWithoutReview {
		pr := ""
		head := ""
		for _, p := range wf.Ctx.PRs {
			if p.Merged {
				pr, head = p.ID, p.MergedHead
				if head == "" {
					head = p.Head
				}
				break
			}
		}
		out = append(out, rowEffect{
			effect: tickets.EffectTellUserMergedWithoutReview,
			event:  tickets.WorkflowPRMerged{WorkflowEventBase: sys, PR: pr, Head: head},
			key:    mergedWithoutReviewKey(wf.Ticket),
		})
	}
	for _, p := range wf.Ctx.PRs {
		if !p.Closed {
			continue
		}
		out = append(out, rowEffect{
			effect: tickets.EffectTellOwnerPRClosed,
			event:  tickets.WorkflowPRClosed{WorkflowEventBase: sys, PR: p.ID},
			key:    prClosedKey(p.ID),
		})
	}
	return out
}

// recordProgress saves what this host has delivered and carried out on the
// workflow row, where a moved ticket's new host reads it.
func (m *Engine) recordProgress(ctx context.Context, wf *tickets.Workflow, progress tickets.WorkflowProgress) error {
	if wf == nil {
		return nil
	}
	if m.tickets == nil {
		if progress.DeliveredMessageID > wf.DeliveredMessageID {
			wf.DeliveredMessageID = progress.DeliveredMessageID
		}
		wf.AppliedEffects = tickets.MergeWorkflowEffects(wf.AppliedEffects, progress.AppliedEffects)
		return nil
	}
	updated, err := m.tickets.RecordWorkflowProgress(ctx, ident.UserPrincipal(), wf.Ticket, m.machine, &progress)
	if err != nil {
		return err
	}
	if updated != nil {
		wf.DeliveredMessageID = updated.DeliveredMessageID
		wf.AppliedEffects = updated.AppliedEffects
	}
	return nil
}

func hasAppliedEffect(wf *tickets.Workflow, key string) bool {
	if wf == nil {
		return false
	}
	for _, have := range wf.AppliedEffects {
		if have == key {
			return true
		}
	}
	return false
}

func (m *Engine) reconcileEffects(ctx context.Context, wf *tickets.Workflow) error {
	if m == nil || m.tickets == nil || wf == nil {
		return nil
	}
	for _, re := range rowEffects(wf) {
		if hasAppliedEffect(wf, re.key) {
			continue
		}
		if m.effects != nil {
			if err := m.effects.WorkflowEffect(ctx, wf.Ticket, re.event, wf, re.effect, nil); err != nil {
				return err
			}
		}
		if err := m.recordProgress(ctx, wf, tickets.WorkflowProgress{AppliedEffects: []string{re.key}}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Engine) cancelChildren(ctx context.Context, children []ident.TicketID) error {
	var errs []error
	for _, child := range children {
		if err := m.cancelChild(ctx, child); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// keepingDependents cancels a child of a cancelled epic. What waited on it
// was decided with the epic, in the same write, so anything that waits now
// started to since, or is a child about to go too: it stays blocked, and the
// user is shown it. The decision is sent only when asked for, as a ticket
// server from before there were any refuses one.
func keepingDependents(cancel func(*tickets.DependentsDecision) error) error {
	err := cancel(nil)
	if errors.Is(err, tickets.ErrNeedsDependentsDecision) {
		return cancel(&tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked})
	}
	return err
}

func (m *Engine) cancelChild(ctx context.Context, child ident.TicketID) error {
	tk, err := m.tickets.Get(ctx, child)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return nil
		}
		return err
	}
	if tk.Status.Terminal() {
		return nil
	}
	wf, err := m.tickets.GetWorkflow(ctx, child)
	if errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrInvalid) {
		cancelled := tickets.StatusCancelled
		err := keepingDependents(func(d *tickets.DependentsDecision) error {
			_, err := m.tickets.Update(ctx, ident.UserPrincipal(), child, &tickets.TicketChange{Status: &cancelled, Dependents: d})
			return err
		})
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	if wf.Stage == tickets.StageDone || wf.Stage == tickets.StageCancelled {
		return nil
	}
	err = keepingDependents(func(d *tickets.DependentsDecision) error {
		_, err := m.Change(ctx, ident.UserPrincipal(), child, &tickets.WorkflowChange{
			Event: tickets.WorkflowCancel{
				WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
				WithChildren:      true,
				Dependents:        d,
			},
		})
		return err
	})
	if err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) {
		return err
	}
	return nil
}

// Workflow event dispatch: the branches mirror the chart and read as one list.
//
//gocognit:ignore
func (m *Engine) deliverMessages(ctx context.Context, wf *tickets.Workflow) error {
	if wf == nil {
		return nil
	}
	for _, msg := range wf.Messages {
		if err := m.deliverMessage(ctx, wf, msg); err != nil {
			return err
		}
	}
	return nil
}

func (m *Engine) deliverMessage(ctx context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error {
	if msg.ID > 0 && wf != nil && wf.DeliveredMessageID >= msg.ID {
		return nil
	}
	if m.effects != nil {
		if err := m.effects.DeliverWorkflowMessage(ctx, wf, msg); err != nil {
			return err
		}
	}
	if msg.ID > 0 && wf != nil {
		return m.recordProgress(ctx, wf, tickets.WorkflowProgress{DeliveredMessageID: msg.ID})
	}
	return nil
}

// syncSessions rebuilds slop-bot's role journal for wf's ticket from the
// workflow row. Only state.db is written; the row's Workers and Approved
// commits are left untouched.
func (m *Engine) syncSessions(ctx context.Context, wf *tickets.Workflow) {
	if m == nil || m.sessions == nil || wf == nil {
		return
	}
	roles := make(map[ident.AgentID]string)
	current := make(map[ident.AgentID]bool)
	// On a task, Lead names the epic's lead (whose session is on the epic
	// ticket), not an agent who worked the task.
	if wf.Ctx.Kind == tickets.WorkflowEpic && wf.Ctx.Lead != "" {
		roles[wf.Ctx.Lead] = roleLead
		current[wf.Ctx.Lead] = true
	}
	if wf.Ctx.Dev != "" {
		roles[wf.Ctx.Dev] = roleDev
		current[wf.Ctx.Dev] = true
	}
	if wf.Ctx.Reviewer != "" {
		roles[wf.Ctx.Reviewer] = roleReview
		current[wf.Ctx.Reviewer] = true
	}
	for _, w := range wf.Ctx.Workers {
		if _, ok := roles[w]; !ok && w != "" {
			roles[w] = roleDev
		}
	}
	if len(roles) == 0 {
		return
	}
	if err := m.sessions.ReplaceForTicketWithCurrent(ctx, wf.Ticket, roles, current); err != nil && m.logger != nil {
		m.logger.Warn("workflow: rebuilding role journal", "ticket", wf.Ticket, "err", err)
	}
}

func effectNames(effects []tickets.Effect) []string {
	out := make([]string, len(effects))
	for i, e := range effects {
		out[i] = string(e)
	}
	return out
}

// isDiscussionWait reports the refusal the chart/lock gives a non-user close
// or cancel while the ticket is in discussion; it is retried later.
func isDiscussionWait(err error) bool {
	var refusal *tickets.WorkflowRefusal
	if errors.As(err, &refusal) {
		return refusal.Reason == "waiting for the user's decision"
	}
	return false
}

// keepsPending reports whether err leaves the outcome unknown enough that
// the same request id must be sent again later.
func keepsPending(err error) bool {
	if errors.Is(err, tickets.ErrOutcomeUnknown) || errors.Is(err, tickets.ErrUnreachable) {
		return true
	}
	// A cancelled request may already have reached the server.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return false
}
