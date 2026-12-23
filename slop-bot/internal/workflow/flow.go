package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/logx"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketlock"
	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Effects is what a workflow transition asks slop-bot to carry out after
// ticketing has accepted it. Every method is called at least once and must
// be idempotent: saving the journal's progress can fail after an effect ran,
// and the next retry calls it again. Resume runs at daemon startup before
// any agent is resumed, so methods must read slop-bot's durable records
// rather than in-memory agent state.
type Effects interface {
	// WorkflowEffect carries out one chart effect (other than cancelling
	// children, which teamflow does through the chart itself). children is
	// the epic's open children from before a cancel.
	WorkflowEffect(ctx context.Context, ticket ident.TicketID, ev tickets.WorkflowEvent, wf *tickets.Workflow, effect tickets.Effect, children []ident.TicketID) error
	// DeliverWorkflowMessage delivers one hand-over or outbox message saved
	// on the workflow row.
	DeliverWorkflowMessage(ctx context.Context, wf *tickets.Workflow, msg tickets.WorkflowMessage) error
}

// Options configures an Engine.
type Options struct {
	Tickets    tickets.TicketingSystem
	Journal    *state.WorkflowJournal
	Deliveries *state.WorkflowDeliveries
	Sessions   *state.WorkflowSessions
	Effects    Effects
	// Machine is this host's name when several hosts share one ticketing
	// server: only the host that holds the ticket's claim acts on its
	// workflow. Blank means this host has the tickets to itself.
	Machine ident.MachineID
	Logger  *slog.Logger
}

// Engine sends workflow changes to ticketing with a durable journal of the
// calls, effects and messages slop-bot still owes.
type Engine struct {
	tickets    tickets.TicketingSystem
	journal    *state.WorkflowJournal
	deliveries *state.WorkflowDeliveries
	sessions   *state.WorkflowSessions
	effects    Effects
	machine    ident.MachineID
	logger     *slog.Logger
	locks      ticketlock.Locks
}

// New builds an Engine over tickets.
func New(o Options) *Engine {
	return &Engine{
		tickets: o.Tickets, journal: o.Journal, deliveries: o.Deliveries,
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
	return m.locks.Lock(ctx, id)
}

// owned reports whether this host has the ticket, as with assignment: a
// ticket claimed on another host is its business, not ours.
func (m *Engine) owned(ctx context.Context, id ident.TicketID) (bool, error) {
	if m == nil || m.machine == "" || m.tickets == nil {
		return true, nil
	}
	tk, err := m.tickets.Get(ctx, id)
	if errors.Is(err, tickets.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return hosts.Other(tk, m.machine) == "", nil
}

// refuseOtherHost returns ErrElsewhere when another host works ticket id.
func (m *Engine) refuseOtherHost(ctx context.Context, id ident.TicketID) error {
	if m == nil || m.machine == "" || m.tickets == nil {
		return nil
	}
	tk, err := m.tickets.Get(ctx, id)
	if errors.Is(err, tickets.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return hosts.Elsewhere(tk, m.machine)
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

type journalMeta struct {
	OpenChildren []ident.TicketID `json:"open_children,omitempty"`
	FromStage    tickets.Stage    `json:"from_stage,omitempty"`
	TargetStage  tickets.Stage    `json:"target_stage,omitempty"`
	Effects      []string         `json:"effects,omitempty"`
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
	if m.journal == nil {
		return m.tickets.ChangeWorkflow(ctx, by, id, ch)
	}
	unlock, err := m.lockTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := m.refuseOtherHost(ctx, id); err != nil {
		return nil, err
	}
	changeJSON, err := encodeChange(ch)
	if err != nil {
		return nil, err
	}
	principalJSON, err := encodePrincipal(by)
	if err != nil {
		return nil, err
	}
	meta := journalMeta{}
	if old, gErr := m.tickets.GetWorkflow(ctx, id); gErr == nil && old != nil {
		meta.OpenChildren = append([]ident.TicketID(nil), old.Ctx.OpenChildren...)
		meta.FromStage = old.Stage
		if step, sErr := tickets.StepWorkflow(old.Ctx.Kind, old.Stage, &old.Ctx, ch.Event); sErr == nil {
			meta.TargetStage = step.Stage
			meta.Effects = effectNames(step.Effects)
		}
	}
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

// Resume retries every journal entry slop-bot still owes (including a close
// or cancel held back while the ticket was in discussion) and reconciles
// slop-bot's journal with the ticketing workflow rows: role sessions and
// undelivered messages are rebuilt from the rows themselves, reading them
// without touching their workers or approved commits.
func (m *Engine) Resume(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if err := m.resumeJournal(ctx); err != nil {
		return err
	}
	m.reconcileRows(ctx)
	return nil
}

func (m *Engine) resumeJournal(ctx context.Context) error {
	if m.journal == nil {
		return nil
	}
	entries, err := m.journal.List(ctx)
	if err != nil {
		return err
	}
	for _, e := range entries {
		unlock, ok := m.locks.TryLock(e.TicketID)
		if !ok {
			continue // a change for this ticket is in flight; it will save its own progress
		}
		fresh, gErr := m.journal.Get(ctx, e.RequestID)
		if errors.Is(gErr, state.ErrNotFound) {
			unlock()
			continue
		}
		if gErr == nil {
			gErr = m.runJournalEntry(ctx, fresh)
		}
		unlock()
		if gErr != nil && m.logger != nil {
			m.logger.Debug("workflow: journal entry still pending", logx.Ticket, e.TicketID, logx.RequestID, e.RequestID, logx.Err, gErr)
		}
	}
	return nil
}

// runJournalEntry checks host ownership and retries one durable entry.
func (m *Engine) runJournalEntry(ctx context.Context, entry *state.WorkflowJournalEntry) error {
	ok, err := m.owned(ctx, entry.TicketID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("ticket %s is worked on another host", entry.TicketID)
	}
	_, err = m.runEntry(ctx, entry)
	return err
}

func (m *Engine) reconcileRows(ctx context.Context) {
	if m.tickets == nil {
		return
	}
	all, err := tickets.ListAll(ctx, m.tickets, &tickets.Query{})
	if err != nil {
		// The ticket server may be down when the daemon starts: the feed
		// and the next pass bring the workflow's rows up when it is back.
		if m.logger != nil {
			m.logger.Warn("workflow: listing tickets to reconcile", logx.Err, err)
		}
		return
	}
	for _, t := range all {
		m.reconcileTicket(ctx, t.ID)
	}
}

func (m *Engine) reconcileTicket(ctx context.Context, id ident.TicketID) {
	ok, err := m.owned(ctx, id)
	if err != nil || !ok {
		return
	}
	wf, err := m.Of(ctx, id)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: reading a workflow row to reconcile", "ticket", id, logx.Err, err)
		}
		return
	}
	if wf == nil {
		return
	}
	m.syncSessions(ctx, wf)
	if err := m.deliverMessages(ctx, wf); err != nil && m.logger != nil {
		m.logger.Debug("workflow: message still undelivered", "ticket", id, logx.Err, err)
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

// RetryTicket retries the journal entries for one ticket. It is called when
// a ticket event arrives, so a close/cancel refused while the ticket was in
// discussion runs once the person resolves the discussion.
func (m *Engine) RetryTicket(ctx context.Context, id ident.TicketID) {
	if m == nil || m.journal == nil {
		return
	}
	unlock, err := m.lockTicket(ctx, id)
	if err != nil {
		return
	}
	defer unlock()
	ok, err := m.owned(ctx, id)
	if err != nil || !ok {
		return
	}
	entries, err := m.journal.ForTicket(ctx, id)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("workflow: reading pending journal entries", "ticket", id, logx.Err, err)
		}
		return
	}
	for _, e := range entries {
		if _, rErr := m.runEntry(ctx, e); rErr != nil && m.logger != nil {
			m.logger.Debug("workflow: journal entry still pending", logx.Ticket, id, logx.RequestID, e.RequestID, logx.Err, rErr)
		}
	}
	if wf, err := m.Of(ctx, id); err == nil && wf != nil {
		if err := m.deliverMessages(ctx, wf); err != nil && m.logger != nil {
			m.logger.Debug("workflow: message still undelivered", "ticket", id, logx.Err, err)
		}
	}
}

// Workflow event dispatch: the branches mirror the chart and read as one list.
//
//gocognit:ignore
func (m *Engine) runEntry(ctx context.Context, entry *state.WorkflowJournalEntry) (*tickets.WorkflowResult, error) {
	ch, err := decodeChange(entry.Change)
	if err != nil {
		return nil, errors.Join(err, m.deleteEntry(ctx, entry.RequestID))
	}
	switch entry.State {
	case state.WorkflowPending, state.WorkflowWaiting:
		return m.runPending(ctx, entry, ch)
	case state.WorkflowEffects:
		return m.runEffects(ctx, entry, ch)
	default:
		return nil, errors.Join(
			fmt.Errorf("teamflow: unknown journal state %q", entry.State),
			m.deleteEntry(ctx, entry.RequestID),
		)
	}
}

func (m *Engine) runPending(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	by, err := decodePrincipal(entry.Principal)
	if err != nil {
		return nil, errors.Join(err, m.deleteEntry(ctx, entry.RequestID))
	}
	res, err := m.tickets.ChangeWorkflow(tickets.WithRequestID(ctx, entry.RequestID), by, entry.TicketID, ch)
	if err != nil {
		if res, ok, rErr := m.recoverApplied(ctx, entry, ch, err); ok {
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
	if !errors.Is(cause, tickets.ErrWorkflowRefused) || m.journal == nil || m.tickets == nil {
		return nil, false, nil
	}
	wf, err := m.tickets.GetWorkflow(ctx, entry.TicketID)
	if err != nil || wf == nil {
		return nil, false, nil
	}
	meta := journalMeta{}
	if len(entry.Meta) > 0 {
		if err := json.Unmarshal(entry.Meta, &meta); err != nil {
			return nil, true, fmt.Errorf("teamflow: decoding journal meta: %w", err)
		}
	}
	if meta.FromStage == "" {
		return nil, false, nil
	}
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
		entry.State = state.WorkflowWaiting
		entry.WaitReason = "ticketing moved past this request; effects need a look"
		saveErr := m.journal.Save(ctx, entry)
		return nil, true, errors.Join(
			fmt.Errorf("teamflow: replay refused after stage moved from %s to %s: %w", meta.FromStage, wf.Stage, cause),
			saveErr,
		)
	}
	return nil, false, nil
}

func (m *Engine) handleChangeError(ctx context.Context, entry *state.WorkflowJournalEntry, err error) error {
	if isDiscussionWait(err) {
		entry.State = state.WorkflowWaiting
		entry.WaitReason = "waiting for the user's decision"
		return errors.Join(err, m.journal.Save(ctx, entry))
	}
	if !keepsPending(err) {
		return errors.Join(err, m.deleteEntry(ctx, entry.RequestID))
	}
	return err
}

func (m *Engine) runEffects(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	wf, err := m.tickets.GetWorkflow(ctx, entry.TicketID)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return nil, errors.Join(err, m.deleteEntry(ctx, entry.RequestID))
		}
		return nil, err
	}
	if err := m.applyEntry(ctx, entry, ch, wf); err != nil {
		return nil, err
	}
	return &tickets.WorkflowResult{Workflow: wf}, nil
}

func (m *Engine) applyEntry(ctx context.Context, entry *state.WorkflowJournalEntry, ch *tickets.WorkflowChange, wf *tickets.Workflow) error {
	meta := journalMeta{}
	if len(entry.Meta) > 0 {
		if err := json.Unmarshal(entry.Meta, &meta); err != nil {
			return fmt.Errorf("teamflow: decoding journal meta: %w", err)
		}
	}
	for i := entry.Applied; i < len(entry.Effects); i++ {
		effect := tickets.Effect(entry.Effects[i])
		var err error
		if effect == tickets.EffectCancelChildren {
			err = m.cancelChildren(ctx, meta.OpenChildren)
		} else if m.effects != nil {
			err = m.effects.WorkflowEffect(ctx, entry.TicketID, ch.Event, wf, effect, meta.OpenChildren)
		}
		if err != nil {
			return errors.Join(err, m.journal.Save(ctx, entry))
		}
		entry.Applied = i + 1
		if err := m.journal.Save(ctx, entry); err != nil {
			return err
		}
	}
	if err := m.deliverMessages(ctx, wf); err != nil {
		return err
	}
	m.syncSessions(ctx, wf)
	return m.journal.Delete(ctx, entry.RequestID)
}

func (m *Engine) cancelChildren(ctx context.Context, children []ident.TicketID) error {
	for _, child := range children {
		wf, err := m.tickets.GetWorkflow(ctx, child)
		if errors.Is(err, tickets.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if wf.Stage == tickets.StageDone || wf.Stage == tickets.StageCancelled {
			continue
		}
		_, err = m.Change(ctx, ident.UserPrincipal(), child, &tickets.WorkflowChange{
			Event: tickets.WorkflowCancel{
				WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
				WithChildren:      true,
			},
		})
		if err != nil && !errors.Is(err, tickets.ErrWorkflowRefused) {
			return err
		}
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
	if msg.ID > 0 && m.deliveries != nil {
		done, err := m.deliveries.Delivered(ctx, wf.Ticket, msg.ID)
		if err != nil || done {
			return err
		}
	}
	if m.effects != nil {
		if err := m.effects.DeliverWorkflowMessage(ctx, wf, msg); err != nil {
			return err
		}
	}
	if msg.ID > 0 && m.deliveries != nil {
		return m.deliveries.Mark(ctx, wf.Ticket, msg.ID)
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
	// On a task, Lead names the epic's lead (whose session is on the epic
	// ticket), not an agent who worked the task.
	if wf.Ctx.Kind == tickets.WorkflowEpic && wf.Ctx.Lead != "" {
		roles[wf.Ctx.Lead] = roleLead
	}
	if wf.Ctx.Dev != "" {
		roles[wf.Ctx.Dev] = roleDev
	}
	if wf.Ctx.Reviewer != "" {
		roles[wf.Ctx.Reviewer] = roleReview
	}
	for _, w := range wf.Ctx.Workers {
		if _, ok := roles[w]; !ok && w != "" {
			roles[w] = roleDev
		}
	}
	if len(roles) == 0 {
		return
	}
	if err := m.sessions.ReplaceForTicket(ctx, wf.Ticket, roles); err != nil && m.logger != nil {
		m.logger.Warn("workflow: rebuilding role journal", "ticket", wf.Ticket, logx.Err, err)
	}
}

// deleteEntry removes a finished journal entry; a delete failure is returned
// instead of disappearing so owed work is never quietly forgotten.
func (m *Engine) deleteEntry(ctx context.Context, requestID string) error {
	if m == nil || m.journal == nil {
		return nil
	}
	return m.journal.Delete(ctx, requestID)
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
