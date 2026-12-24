package tickets

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// The rules every implementation enforces. They are pure checks on the
// state an implementation has loaded, so it calls them inside the
// transaction that writes the change: the state they judge can't move
// before the write commits.
//
// They tell the user from agents to guard against a confused agent, not a
// malicious one (see ident.Principal).

var (
	// ErrNotFound is also what a malformed ticket id gets: no ticket has it.
	ErrNotFound = errors.New("tickets: not found")
	// ErrInvalid is a request that can never succeed as made: a blank
	// title, an unknown status, a blank comment.
	ErrInvalid          = errors.New("tickets: invalid request")
	ErrInvalidPrincipal = errors.New("tickets: invalid principal")
	// ErrNotPermitted is the principal not being allowed to make the change.
	// Each refusal below wraps it.
	ErrNotPermitted = errors.New("tickets: not permitted")
	// ErrInvalidTransition is a status move the transition table lacks.
	ErrInvalidTransition = errors.New("tickets: invalid status transition")
	// ErrCycle is a blocker that would make a ticket wait on itself, which
	// would leave it unschedulable forever with nothing to say so.
	ErrCycle = errors.New("tickets: blocker would create a cycle")
	// ErrBlocked refuses starting the work on a ticket with open blockers.
	ErrBlocked = errors.New("tickets: ticket has open blockers")
	// ErrStatusChanged refuses a change whose IfStatus no longer holds.
	ErrStatusChanged = errors.New("tickets: the ticket's status changed")
	// ErrSpecChanged refuses a change whose IfAgent no longer holds.
	ErrSpecChanged = errors.New("tickets: the ticket's agent spec changed")
	// ErrShareChanged refuses a change whose IfShare no longer holds.
	ErrShareChanged = errors.New("tickets: the ticket's shared issue changed")
	// ErrIssueShared refuses linking a ticket to an issue another ticket is
	// shared as: each would undo the other's title and state.
	ErrIssueShared = errors.New("tickets: another ticket is shared as that issue")
	// ErrVersionChanged refuses a change whose IfVersion no longer holds.
	ErrVersionChanged = errors.New("tickets: the ticket changed since it was read")
	// ErrClaimed refuses a claim or release of a ticket another machine
	// holds.
	ErrClaimed = errors.New("tickets: another machine holds the ticket's claim")

	// ErrWaitedOn refuses deleting a ticket others wait on: deleting it
	// would silently unblock them (DeleteOptions.UnblockWaiting).
	ErrWaitedOn = errors.New("tickets: other tickets wait on this one")

	// ErrRequestReused refuses a write whose request id (WithRequestID)
	// already names a different one.
	ErrRequestReused = fmt.Errorf("%w: the request id was used for a different write", ErrInvalid)

	// ErrUnreachable is a remote system that couldn't be asked, or whose
	// answer never came. A write that fails with it alone was never sent.
	ErrUnreachable = errors.New("tickets: the ticket server can't be reached")
	// ErrOutcomeUnknown is a write that was sent and never answered: it may
	// have landed. Making it again under the same request id settles it.
	ErrOutcomeUnknown = fmt.Errorf("%w, and whether the write landed isn't known", ErrUnreachable)

	ErrInvalidCursor  = errors.New("tickets: invalid cursor")
	ErrAlreadyStarted = errors.New("tickets: already started")
	ErrStopped        = errors.New("tickets: stopped")
)

var (
	// ErrAutoMergeUserOnly: otherwise a misbehaving agent could grant itself
	// merge rights.
	ErrAutoMergeUserOnly = fmt.Errorf("%w: only the user may set AutoMerge", ErrNotPermitted)
	// ErrShareUserOnly: sharing publishes the ticket.
	ErrShareUserOnly = fmt.Errorf("%w: only the user may share a ticket or stop sharing it", ErrNotPermitted)
	// ErrUrgentNotAllowed: agents_may_set_urgent is off.
	ErrUrgentNotAllowed = fmt.Errorf("%w: agents may not change Urgent (agents_may_set_urgent is off)", ErrNotPermitted)
	// ErrUrgentReasonRequired: an agent marking a ticket urgent must say
	// why, so the user can judge it.
	ErrUrgentReasonRequired = fmt.Errorf("%w: an agent marking a ticket urgent must give a reason", ErrInvalid)
	// ErrUrgentAndBackground: the two flags pull opposite ways.
	ErrUrgentAndBackground = fmt.Errorf("%w: a ticket is either urgent or background, not both", ErrInvalid)
	// ErrNotPutOffable: the other tickets aren't waiting for the user to
	// decide whether they are worked at all.
	ErrNotPutOffable = fmt.Errorf("%w: only an unfinished ticket an agent filed, and no one is assigned, can be put off", ErrInvalid)
	// ErrBackgroundUserOnly: only the user may take a ticket out of the
	// background.
	ErrBackgroundUserOnly = fmt.Errorf("%w: only the user may clear Background", ErrNotPermitted)
	// ErrUserOnly covers what only a person decides: assignment, and
	// reopening a finished ticket.
	ErrUserOnly = fmt.Errorf("%w: only the user may do this", ErrNotPermitted)
	// ErrNotOnMachine refuses an agent whose ticket the calling machine
	// doesn't hold the claim of (the package doc, "Who is acting").
	ErrNotOnMachine = fmt.Errorf("%w: this machine doesn't hold the claim of the agent's ticket", ErrNotPermitted)
	// ErrOtherMachine refuses a machine claiming or releasing for another.
	ErrOtherMachine = fmt.Errorf("%w: a machine claims and releases only for itself", ErrNotPermitted)
	// ErrNotEditable refuses an agent editing a ticket that is neither its
	// own nor one it filed that hasn't started.
	ErrNotEditable = fmt.Errorf("%w: an agent may edit only its own ticket, "+
		"or one it filed that is still preparing or open. To ask for a change, comment on it", ErrNotPermitted)
	// ErrAutoMergeScopeLocked refuses an agent rewriting a ticket it filed
	// that has AutoMerge.
	ErrAutoMergeScopeLocked = fmt.Errorf("%w: an agent may not rewrite a ticket it filed that has AutoMerge. "+
		"To change it, comment on it", ErrNotPermitted)
	// ErrStatusNotPermitted refuses an agent moving the status of a ticket
	// other than its own.
	ErrStatusNotPermitted = fmt.Errorf("%w: an agent moves only its own ticket's status, "+
		"and may only cancel a ticket it filed", ErrNotPermitted)
	// ErrBlockersNotEditable is ErrNotEditable for blockers. Gating another
	// agent's work, or a person's, is a person's call.
	ErrBlockersNotEditable = fmt.Errorf("%w: an agent may edit the blockers only of its own ticket, "+
		"or of one it filed that is still preparing or open. To ask for this one, comment on it", ErrNotPermitted)
	// ErrBlockerNotRemovable refuses an agent removing an edge it did not
	// add. A person's edge is often a deliberate hold on work.
	ErrBlockerNotRemovable = fmt.Errorf("%w: an agent may remove only a blocker it added itself. "+
		"To ask for this one to be lifted, comment on the ticket", ErrNotPermitted)
)

// CheckPrincipal refuses a malformed principal.
func CheckPrincipal(by ident.Principal) error {
	if !by.Valid() {
		return fmt.Errorf("%w: %+v", ErrInvalidPrincipal, by)
	}
	return nil
}

// CheckNew judges a ticket to be filed by `by`. The implementation still
// sets an agent's ticket's AutoMerge from its parent (InheritedAutoMerge).
func CheckNew(by ident.Principal, cfg *Config, nt *NewTicket) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	if strings.TrimSpace(nt.Title) == "" {
		return fmt.Errorf("%w: a ticket needs a title", ErrInvalid)
	}
	if err := checkText(nt.Title, nt.Body, nt.UrgentReason); err != nil {
		return err
	}
	switch nt.Status {
	case "", StatusPreparing:
	case StatusOpen:
		if !by.IsUser() {
			return fmt.Errorf("%w: an agent's ticket starts preparing", ErrNotPermitted)
		}
	default:
		return fmt.Errorf("%w: a ticket starts preparing or open, not %q", ErrInvalid, nt.Status)
	}
	if nt.AutoMerge && !by.IsUser() {
		return ErrAutoMergeUserOnly
	}
	if err := checkUrgent(by, cfg, &UrgentChange{Urgent: nt.Urgent, Reason: nt.UrgentReason}, nt.Urgent); err != nil {
		return err
	}
	if nt.Urgent && nt.Background {
		return ErrUrgentAndBackground
	}
	if err := checkNeeds(by, nil, nt.Needs); err != nil {
		return err
	}
	if err := checkNewWorkflow(by, nt.Workflow); err != nil {
		return err
	}
	return checkRepos(nt.Repos)
}

// checkNewWorkflow judges a workflow filed with the ticket: the user may file
// an epic or a task, and an agent may file only a task under its own ticket.
func checkNewWorkflow(by ident.Principal, w *Workflow) error {
	if w == nil {
		return nil
	}
	clean, err := PrepareNewWorkflow(w)
	if err != nil {
		return err
	}
	// The row id, messages and progress markers belong to the server.
	clean.Ticket, clean.Messages = "", nil
	clean.DeliveredMessageID, clean.AppliedEffects = 0, nil
	clean.CreatedAt, clean.UpdatedAt = time.Time{}, time.Time{}
	*w = *clean
	if by.IsUser() {
		return nil
	}
	if w.Ctx.Kind != WorkflowTask {
		return fmt.Errorf("%w: only the user may file a %s workflow", ErrNotPermitted, w.Ctx.Kind)
	}
	if by.Ticket == "" || WorkflowParent(w) != by.Ticket {
		return fmt.Errorf("%w: an agent's task workflow belongs under its own ticket", ErrNotPermitted)
	}
	return nil
}

// InitialStatus is the status a NewTicket that passed CheckNew starts in.
func InitialStatus(nt *NewTicket) Status {
	if nt.Status == "" {
		return StatusPreparing
	}
	return nt.Status
}

// InheritedAutoMerge is the AutoMerge a ticket filed by `by` gets: the
// user's choice, or the creating ticket's for an agent.
func InheritedAutoMerge(by ident.Principal, nt *NewTicket, parent *Ticket) bool {
	if by.IsUser() {
		return nt.AutoMerge
	}
	return parent.AutoMerge
}

// InheritedRepos is the repos a ticket filed by `by` gets: what it was
// filed with, or, for an agent's filing that names none, the creating
// ticket's. A follow-up is nearly always in the code its filer was in, and
// without repos its agent would get no worktree to work in.
func InheritedRepos(by ident.Principal, nt *NewTicket, parent *Ticket) []string {
	if by.IsUser() || len(nt.Repos) > 0 || parent == nil {
		return nt.Repos
	}
	return slices.Clone(parent.Repos)
}

// CheckChange judges change to cur by `by`.
func CheckChange(by ident.Principal, cfg *Config, cur *Ticket, change *TicketChange) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	// Only the workflow's parent counts: an agent that filed a ticket
	// outside the workflow moves only its own ticket's status.
	parent := change.ParentTicket
	if err := CheckDecision(change.Dependents, change.Status != nil && *change.Status == StatusCancelled); err != nil {
		return err
	}
	if err := checkPreconditions(by, cur, change); err != nil {
		return err
	}
	// A retried status call (an agent sending done twice, or raising
	// another discussion while in one) changes nothing but its comment, so
	// it isn't refused for the ticket having become uneditable.
	retried := TicketChange{
		Status: change.Status, IfStatus: change.IfStatus, IfAgent: change.IfAgent, IfShare: change.IfShare, IfVersion: change.IfVersion,
		Comment: change.Comment, ParentTicket: change.ParentTicket, InWorkflow: change.InWorkflow,
		// It edits the waiting tickets, not this one: see CheckDependents.
		Dependents: change.Dependents,
	}
	if change.Status != nil && *change.Status == cur.Status && *change == retried {
		return nil
	}
	if !by.IsUser() {
		if err := checkAgentChange(by, cur, change, parent); err != nil {
			return err
		}
	}
	if err := checkFields(change); err != nil {
		return err
	}
	if change.Urgent != nil {
		if err := checkUrgent(by, cfg, change.Urgent, true); err != nil {
			return err
		}
	}
	if err := checkBackground(by, cur, change); err != nil {
		return err
	}
	if err := checkPutOff(by, cur, change); err != nil {
		return err
	}
	if change.Needs != nil {
		if err := checkNeeds(by, cur.Needs, *change.Needs); err != nil {
			return err
		}
	}
	return checkStatusChange(by, cur, change, parent)
}

// checkStatusChange allows a parent agent to close its child done once the
// child's work is finished (a merged PR awaiting the lead's close), even when
// the child never left preparing/open/in_progress. Blockers still gate it;
// non-parents and the user keep the ordinary transitions.
func checkStatusChange(by ident.Principal, cur *Ticket, change *TicketChange, parent ident.TicketID) error {
	if change.Status == nil {
		return nil
	}
	parentClose := !by.IsUser() && *change.Status == StatusDone && parent == by.Ticket &&
		onlyStatusComment(change) && unfinishedWork(cur.Status)
	if !parentClose {
		return checkTransition(cur, *change.Status, change.InWorkflow)
	}
	if len(cur.BlockedBy) > 0 {
		return fmt.Errorf("%w: %s waits on %d open blocker(s)", ErrBlocked, cur.ID, len(cur.BlockedBy))
	}
	return nil
}

func unfinishedWork(status Status) bool {
	return status == StatusPreparing || status == StatusOpen || status == StatusInProgress
}

// checkPreconditions judges what holds whatever the change is: its
// conditions on what the caller read, and its comment. They come first, so
// even a retried status call is refused under a stale condition.
func checkPreconditions(by ident.Principal, cur *Ticket, change *TicketChange) error {
	if change.IfStatus != nil && *change.IfStatus != cur.Status {
		return fmt.Errorf("%w: it is %s, not %s", ErrStatusChanged, cur.Status, *change.IfStatus)
	}
	if change.IfAgent != nil && *change.IfAgent != cur.Agent {
		return fmt.Errorf("%w: it is %+v, not %+v", ErrSpecChanged, cur.Agent, *change.IfAgent)
	}
	if change.IfShare != nil && *change.IfShare != cur.Share {
		return fmt.Errorf("%w: it is %+v, not %+v", ErrShareChanged, cur.Share, *change.IfShare)
	}
	if change.IfVersion != nil && *change.IfVersion != cur.Version {
		return fmt.Errorf("%w: it is at version %q, not %q", ErrVersionChanged, cur.Version, *change.IfVersion)
	}
	if change.Comment != nil {
		return CheckComment(by, *change.Comment)
	}
	return nil
}

// checkAgentChange is what an agent may not change that the user may.
func checkAgentChange(by ident.Principal, cur *Ticket, change *TicketChange, parent ident.TicketID) error {
	if change.Share != nil {
		return ErrShareUserOnly
	}
	// Before editability, so an agent reopening its finished ticket hears
	// that reopening is the user's, not that the ticket isn't its to edit.
	if change.Status != nil {
		if err := checkStatusAuthority(by, cur, *change.Status, parent); err != nil {
			return err
		}
		if *change.Status == StatusDone && parent == by.Ticket && onlyStatusComment(change) {
			return nil
		}
	}
	if !AgentMayEdit(by, cur) {
		return fmt.Errorf("%w (%s is %s)", ErrNotEditable, cur.ID, cur.Status)
	}
	// AutoMerge is granted against what a ticket says. A filer rewriting its
	// filing afterwards would steer what merges without a person.
	if by.Ticket != cur.ID && cur.AutoMerge && changesScope(change) {
		return fmt.Errorf("%w (%s)", ErrAutoMergeScopeLocked, cur.ID)
	}
	if change.AutoMerge != nil {
		return ErrAutoMergeUserOnly
	}
	return nil
}

// checkFields refuses values no one may set.
func checkFields(change *TicketChange) error {
	if change.Title != nil && strings.TrimSpace(*change.Title) == "" {
		return fmt.Errorf("%w: a ticket needs a title", ErrInvalid)
	}
	texts := []string{deref(change.Title), deref(change.Body)}
	if change.Urgent != nil {
		texts = append(texts, change.Urgent.Reason)
	}
	if err := checkText(texts...); err != nil {
		return err
	}
	if change.Share != nil {
		if err := checkShare(change.Share); err != nil {
			return err
		}
	}
	if change.Repos != nil {
		return checkRepos(*change.Repos)
	}
	return nil
}

var shareProject = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9_.-]+$`)

// checkShare refuses half a link. The zero Share is none.
func checkShare(s *Share) error {
	if !s.Shared() {
		return nil
	}
	if !shareProject.MatchString(s.Project) || s.Issue < 0 || strings.TrimSpace(string(s.Machine)) == "" {
		return fmt.Errorf("%w: a shared ticket needs an owner/name in lowercase, an issue number and a machine, not %+v", ErrInvalid, *s)
	}
	return nil
}

// changesScope reports whether c changes what the work is: the fields a
// user's AutoMerge grant was made against.
func changesScope(c *TicketChange) bool {
	return c.Title != nil || c.Body != nil || c.Repos != nil || c.Agent != nil
}

// checkStatusAuthority is who may move a ticket's status. The user may make
// any move. An agent moves its own ticket's, and may only cancel one it
// filed: moving a filing on to open or in_progress itself would skip the
// refinement another agent is meant to give it. Leaving discussion is the
// user's too: a discussion is a risky decision waiting for a person, and an
// agent that took its ticket out (or walked it on to done) would skip the
// review the discussion exists for.
func checkStatusAuthority(by ident.Principal, cur *Ticket, to Status, parent ident.TicketID) error {
	if by.IsUser() || to == cur.Status {
		return nil
	}
	if cur.Status.Terminal() {
		return fmt.Errorf("%w: reopening %s", ErrUserOnly, cur.ID)
	}
	if cur.Status == StatusDiscussion {
		return fmt.Errorf("%w: taking %s out of discussion", ErrUserOnly, cur.ID)
	}
	if by.Ticket != cur.ID {
		if parent == by.Ticket && to == StatusDone {
			return nil
		}
		if to != StatusCancelled {
			return fmt.Errorf("%w (%s to %s)", ErrStatusNotPermitted, cur.ID, to)
		}
	}
	return nil
}

func onlyStatusComment(c *TicketChange) bool {
	return c.Title == nil && c.Body == nil && c.Agent == nil && c.AutoMerge == nil &&
		c.Urgent == nil && c.Background == nil && c.PutOff == nil && c.Repos == nil && c.Share == nil
}

func checkTransition(cur *Ticket, to Status, inWorkflow bool) error {
	if !to.Valid() {
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, to)
	}
	if !CanTransition(cur.Status, to) {
		return fmt.Errorf("%w: %s to %s", ErrInvalidTransition, cur.Status, to)
	}
	// Into in_progress from any status: there is no telling here whether the
	// work started before, so a ticket that waits on something waits, even
	// one blocked mid-work and coming back from a discussion.
	if to == StatusInProgress && cur.Status != StatusInProgress && len(cur.BlockedBy) > 0 {
		return fmt.Errorf("%w: %s waits on %d open blocker(s)", ErrBlocked, cur.ID, len(cur.BlockedBy))
	}
	// Outside the workflow a ticket gets to done only from in_progress, as
	// the table has it, so work already under way can still finish; the
	// workflow holds a blocked ticket back from done wherever it is.
	if inWorkflow && to == StatusDone && cur.Status != StatusDone && len(cur.BlockedBy) > 0 {
		return fmt.Errorf("%w: %s waits on %d open blocker(s)", ErrBlocked, cur.ID, len(cur.BlockedBy))
	}
	return nil
}

// checkUrgent: the user may always change Urgent. An agent may change it
// only when the config allows, and setting it needs a reason. touched is
// whether the request changes the flag at all.
func checkUrgent(by ident.Principal, cfg *Config, u *UrgentChange, touched bool) error {
	if !u.Urgent && strings.TrimSpace(u.Reason) != "" {
		return fmt.Errorf("%w: an urgent reason without Urgent", ErrInvalid)
	}
	if !touched || by.IsUser() {
		return nil
	}
	if !cfg.AgentsMaySetUrgent {
		return ErrUrgentNotAllowed
	}
	if u.Urgent && strings.TrimSpace(u.Reason) == "" {
		return ErrUrgentReasonRequired
	}
	return nil
}

// checkBackground: an agent may put a ticket it may edit into the
// background but not take one out, and no change may leave a ticket both
// urgent and background.
func checkBackground(by ident.Principal, cur *Ticket, change *TicketChange) error {
	if change.Background != nil && !*change.Background && cur.Background && !by.IsUser() {
		return ErrBackgroundUserOnly
	}
	if change.Urgent == nil && change.Background == nil {
		return nil
	}
	if next := ApplyChange(cur, change); next.Urgent && next.Background {
		return ErrUrgentAndBackground
	}
	return nil
}

// checkPutOff: putting a ticket off takes it from what waits on the user,
// so only they may, and only while it does wait on them.
func checkPutOff(by ident.Principal, cur *Ticket, change *TicketChange) error {
	c := change.PutOff
	switch {
	case c == nil:
		return nil
	case !by.IsUser():
		return fmt.Errorf("%w: putting a ticket off", ErrUserOnly)
	case !c.PutOff && strings.TrimSpace(c.Reason) != "":
		return fmt.Errorf("%w: a reason to put a ticket off, without putting it off", ErrInvalid)
	case c.PutOff && (!cur.AgentCreated() || !ApplyChange(cur, change).PutOff):
		return fmt.Errorf("%w (%s)", ErrNotPutOffable, cur.ID)
	}
	return checkText(c.Reason)
}

func checkRepos(repos []string) error {
	for _, r := range repos {
		if strings.TrimSpace(r) == "" {
			return fmt.Errorf("%w: a blank repo", ErrInvalid)
		}
	}
	return nil
}

// CheckAssign refuses anyone but a user: assignment is the user's. With
// autonomy on, the bot assigns an agent's new ticket through
// NewTicket.Assignee, not here.
func CheckAssign(by ident.Principal) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	if !by.IsUser() {
		return fmt.Errorf("%w: assigning a ticket", ErrUserOnly)
	}
	return nil
}

// CheckComment refuses a blank comment.
func CheckComment(by ident.Principal, body string) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("%w: a blank comment", ErrInvalid)
	}
	return checkText(body)
}

// checkText refuses a NUL: no store keeps one faithfully, and SQLite's
// would fail with an error that names none of the caller's mistake.
func checkText(texts ...string) error {
	for _, t := range texts {
		if strings.ContainsRune(t, 0) {
			return fmt.Errorf("%w: text with a NUL byte", ErrInvalid)
		}
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// UrgentReason is the reason as stored: trimmed, and blank unless urgent.
func UrgentReason(urgent bool, reason string) string {
	if !urgent {
		return ""
	}
	return strings.TrimSpace(reason)
}

// AgentMayEdit is which tickets an agent may change, blockers included: its
// own while it is live, or one it filed that nobody has started (the
// follow-ups it splits off, which it must be able to chain and correct).
// Anything else is another agent's work or a person's queue, and changing
// those silently changes what the fleet is handed.
func AgentMayEdit(by ident.Principal, t *Ticket) bool {
	if by.Ticket == t.ID {
		return !t.Status.Terminal()
	}
	filed := t.CreatedBy.Kind == ident.Agent && t.CreatedBy.Agent == by.Agent
	return filed && (t.Status == StatusPreparing || t.Status == StatusOpen)
}

// CheckBlockerEdit judges `by` changing t's blockers.
func CheckBlockerEdit(by ident.Principal, t *Ticket) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	if !by.IsUser() && !AgentMayEdit(by, t) {
		return fmt.Errorf("%w (%s is %s)", ErrBlockersNotEditable, t.ID, t.Status)
	}
	return nil
}

// CheckBlockerRemoval judges `by` removing an edge addedBy added: the user
// may remove any, an agent only its own. Call it only for an edge that
// exists: removing none is a no-op, not a refusal.
func CheckBlockerRemoval(by ident.Principal, addedBy ident.Principal) error {
	if by.IsUser() {
		return nil
	}
	if addedBy.Kind != ident.Agent || addedBy.Agent != by.Agent {
		return fmt.Errorf("%w (added by %s)", ErrBlockerNotRemovable, addedBy)
	}
	return nil
}

// CheckClaim judges `by` claiming cur for machine, and reports whether the
// claim is new: one the machine holds already is a no-op.
func CheckClaim(by ident.Principal, cur *Ticket, machine *Machine) (bool, error) {
	if err := checkClaimant(by, machine.ID); err != nil {
		return false, err
	}
	if err := CheckLabels(machine.Provides); err != nil {
		return false, err
	}
	switch cur.ClaimedBy {
	case machine.ID:
		return false, nil
	case "":
	default:
		return false, fmt.Errorf("%w: %s holds %s", ErrClaimed, cur.ClaimedBy, cur.ID)
	}
	if unmet := Unmet(cur.Needs, machine.Provides); len(unmet) > 0 {
		return false, fmt.Errorf("%w: %s needs %s", ErrUnmetNeeds, cur.ID, strings.Join(unmet, ", "))
	}
	return true, nil
}

// CheckRelease judges `by` releasing machine's claim of cur, and reports
// whether there is one to release: an unclaimed ticket is a no-op.
func CheckRelease(by ident.Principal, cur *Ticket, machine ident.MachineID) (bool, error) {
	if err := checkClaimant(by, machine); err != nil {
		return false, err
	}
	switch cur.ClaimedBy {
	case machine:
		return true, nil
	case "":
		return false, nil
	}
	return false, fmt.Errorf("%w: %s holds %s, not %s", ErrClaimed, cur.ClaimedBy, cur.ID, machine)
}

// CheckOnMachine judges machine calling for the agent that works home. Only
// a system that several machines reach needs it.
func CheckOnMachine(home *Ticket, machine ident.MachineID) error {
	if home.ClaimedBy != machine {
		return fmt.Errorf("%w (%s)", ErrNotOnMachine, home.ID)
	}
	return nil
}

// CheckOwnClaim judges the machine caller claiming or releasing for named.
func CheckOwnClaim(caller, named ident.MachineID) error {
	if named != caller && strings.TrimSpace(string(named)) != "" {
		return fmt.Errorf("%w (%s)", ErrOtherMachine, named)
	}
	return nil
}

// checkClaimant: claims are the user's, made by slop-bot's daemon on the
// user's behalf. Where work runs is the scheduler's call, not an agent's.
func checkClaimant(by ident.Principal, machine ident.MachineID) error {
	if err := CheckPrincipal(by); err != nil {
		return err
	}
	if !by.IsUser() {
		return fmt.Errorf("%w: claiming a ticket", ErrUserOnly)
	}
	if strings.TrimSpace(string(machine)) == "" {
		return fmt.Errorf("%w: a claim needs a machine", ErrInvalid)
	}
	return nil
}
