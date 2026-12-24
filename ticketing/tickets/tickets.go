// Package tickets is the seam between slop-bot and whatever tracks its
// tickets: the TicketingSystem interface, the types it speaks in, the rules
// every implementation enforces (rules.go) and the event policy that says
// what each write puts on the feed (policy.go). slop-bot's local mode is the
// first implementation and slop-tickets will be the next; both import this
// module and run its conformance suite (package conformance), so neither
// can drift from the rules.
//
// # Who is acting
//
// Every mutating call names its principal: the user, or an agent working
// a ticket. An implementation judges the call by it, and trusts the caller
// to have named it truly. Local mode can: its one caller is the daemon,
// which knows each agent by its token. A remote system can't take that on
// faith from just anyone, so slop-bot reaches it with a credential bound to
// one user and one machine (ident.MachineID), and the system trusts that
// credential to speak for the user, and for an agent only on a ticket that
// machine holds the claim of (Claim). A leaked credential is then the
// user's on that machine, not every agent everywhere, and a confused
// machine can't act for another's agents. The rules themselves run in the
// system, the server for a remote one, never as a client-side check: a
// client is the party they guard against.
package tickets

import (
	"context"
	"time"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// LocalMode is implemented by a ticketing system that is one host's own
// store, called directly rather than through a machine-authenticated server.
// Such a store has no claims unless someone made them, so it may record
// workflow progress on an unclaimed ticket; a caller through the server still
// needs the ticket's claim.
type LocalMode interface {
	LocalMode() bool
}

// Stores is implemented by a ticketing system that can say which store a
// ticket is in (ident.StoreID).
type Stores interface {
	// StoreOf is the id of the store that issued id. It is "", with no
	// error, when the system can't say: a slop-tickets server too old to
	// report one.
	StoreOf(ctx context.Context, id ident.TicketID) (ident.StoreID, error)
}

// TicketingSystem is what slop-bot needs from a ticketing system.
//
// Every mutating call takes the acting principal: the user, or an agent
// calling with its token. The rules in rules.go key on it. Reads take none:
// everyone may read every ticket.
//
// # The event feed
//
// Events() delivers every change, each event carrying a Cursor. The
// consumer (the bot) stores the cursor of the last event it has handled,
// and passes it to Start after a restart to resume just after it.
//
// Order is per ticket: one ticket's events come in the order its changes
// committed. Across tickets the feed promises nothing, so a system may
// shard its log. And the feed has no gaps: resuming from an event's cursor
// delivers every event the feed would have delivered after it, including
// those of writes that were still open when it was sent. A system whose
// positions are handed out before commit (a Postgres sequence) has to
// order its log by commit instead, with a single sequencer behind an
// outbox, say, or a later-committing write would land behind a cursor
// already handed out and never be delivered. An open write holds back
// nothing committed: an event is delivered once its write commits,
// whatever else is in flight.
//
// Delivery is at least once. An event can come again: after a crash
// between handling it and storing its cursor, or when Start is given an
// older cursor than the last one handled. Consumers must be idempotent.
// That is cheap here because events are thin: they name the ticket and what
// kind of change it was, not the change itself, so a consumer re-reads the
// ticket with Get and acts on its current state. Handling an event twice is
// then just reading the same ticket twice.
//
// Nothing is ever dropped. Backpressure is the consumer's pace: an
// implementation keeps its events in a durable, ordered log, and its feed
// blocks on the send until the consumer takes the event. Writers are never
// held up by a slow consumer, since they only append to the log, and the
// feed holds at most one batch in memory however far behind it is. A
// consumer that stops reading for an hour costs nothing but latency, and
// one that restarts resumes from its cursor. Buffering in memory instead
// would either grow without bound or have to drop, and dropping an
// "unblocked" event would leave a ticket silently unscheduled.
//
// The log needn't grow for ever: an implementation may prune events past
// a retention period, but only those at or before the cursor the consumer
// has stored as handled (and handed to the pruning), so a consumer that
// resumes from its cursor still misses nothing.
type TicketingSystem interface {
	// Start begins delivering events after the cursor (the zero Cursor
	// means from the first event). ctx bounds the setup only; the feed runs
	// until Stop. A system starts at most once.
	Start(ctx context.Context, after Cursor) error
	// Stop ends the feed and releases everything Start acquired. Events()
	// is closed once Stop returns nil. Stop is safe to call more than once,
	// and without Start.
	Stop(ctx context.Context) error
	// Events is the feed. It is the same channel before and after Start.
	// It closes only at Stop: a feed that can't reach its log keeps
	// retrying, and says so in Health.
	Events() <-chan TicketEvent
	// Health is how the feed is doing: whether its last attempt to read
	// the system's log failed, and since when. A remote system's feed can
	// lose its connection for a while, and without this a quiet feed would
	// look the same as one that has stopped hearing anything.
	Health() FeedHealth

	// Get returns the ticket with its comments and open blockers, or
	// ErrNotFound.
	Get(ctx context.Context, id ident.TicketID) (*Ticket, error)
	// List returns a page of the tickets matching q (all of them when q is
	// nil), in creation order; ListAll reads every page. Their Comments
	// are left nil unless q.WithComments asks for them.
	List(ctx context.Context, q *Query) (*TicketPage, error)
	// CountOutstandingAgentCreated counts the tickets agents created that
	// are not yet done or cancelled: the autonomy budget's measure.
	CountOutstandingAgentCreated(ctx context.Context) (int, error)
	// Blockers returns ticket's blocker edges both ways, done or not.
	Blockers(ctx context.Context, ticket ident.TicketID) (*BlockerSet, error)

	// Create files a ticket. See NewTicket for what an agent may set.
	Create(ctx context.Context, by ident.Principal, nt *NewTicket) (*Ticket, error)
	// Update applies the non-nil fields of change, atomically.
	Update(ctx context.Context, by ident.Principal, id ident.TicketID, change *TicketChange) (*Ticket, error)
	// Assign sets the ticket's assignee; a blank one unassigns it.
	Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee UserID) (*Ticket, error)
	// Comment adds a comment to the ticket.
	Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*Comment, error)

	// AddBlocker records that ticket waits on blocker, refusing an edge
	// that would make the graph cyclic (ErrCycle). The check commits with
	// the insert: two opposite edges added at once can't both land.
	AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*BlockerChange, error)
	// RemoveBlocker lifts the edge. Removing one that isn't there changes
	// nothing and is not an error.
	RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*BlockerChange, error)

	// Claim records that machine works the ticket, so another of the
	// user's machines doesn't start an agent on it too. One another machine
	// holds is refused with ErrClaimed, and one that needs what machine
	// doesn't provide with ErrUnmetNeeds: judged with the write, so a need
	// added since the machine read the ticket counts. Claiming one the
	// machine holds already changes nothing, whatever the ticket has come
	// to need: needs gate taking work up, not carrying it on where it is.
	// Only the host's name the claim shows (ClaimedHost) follows the latest.
	// Only the user (slop-bot's daemon, for the user) claims. A claim says
	// where the work runs, not what the ticket is, so it doesn't change
	// Version, and taking one isn't on the feed: the machines that lost the
	// race have nothing to do about it.
	Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *Machine) (*Ticket, error)
	// Release lets go of machine's claim. Releasing an unclaimed ticket
	// changes nothing; one another machine holds is refused with
	// ErrClaimed, so a person clearing a dead machine's claim names it.
	// Letting a claim go is on the feed (EventReleased): the other machines
	// passed the ticket over while it was held, and nothing else may come to
	// say it is free.
	Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*Ticket, error)

	// GetWorkflow returns the ticket's workflow with OpenChildren filled from
	// its child tickets, or ErrNotFound when it has no workflow row.
	GetWorkflow(ctx context.Context, id ident.TicketID) (*Workflow, error)
	// ListWorkflows returns the workflow rows in one call; only unfinished
	// ones unless includeFinished is set.
	ListWorkflows(ctx context.Context, includeFinished bool) ([]*Workflow, error)
	// EnsureWorkflow creates a workflow row at its first stage for a ticket
	// with none (user only) and returns the existing or newly written row.
	// Creation records only the lead and links; ImportWorkflow is the
	// later-stage call for migrations.
	EnsureWorkflow(ctx context.Context, by ident.Principal, w *Workflow) (*Workflow, error)
	// ImportWorkflow inserts a workflow at any stage with its recorded context
	// for migrations (user only, insert-only); it never overwrites a row or
	// changes the ticket's status.
	ImportWorkflow(ctx context.Context, by ident.Principal, w *Workflow) (*Workflow, error)
	// ChangeWorkflow runs the ticket's workflow event through the chart and
	// saves the new stage, the hand-over/outbox message (when given), and the
	// workflow ticket event in one transaction. OpenChildren is read from the
	// child tickets in that same transaction. A refused event is a
	// *WorkflowRefusal saying why nothing changed.
	ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *WorkflowChange) (*WorkflowResult, error)
	// RecordWorkflowProgress records what the host holding the ticket's claim
	// has delivered and carried out for its workflow: the highest workflow
	// message id it has delivered and the effect keys it has applied. The call
	// is idempotent: the delivered id advances monotonically and applied
	// effects are unioned, so repeating an update changes nothing. A host that
	// does not hold the ticket's claim is refused with ErrClaimed.
	RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *WorkflowProgress) (*Workflow, error)
}

// FeedHealth is the feed's state as Health reports it.
type FeedHealth struct {
	// Err is why the feed's last read of the log failed, or nil when it
	// succeeded. The feed retries on its own, and the next good read
	// clears it.
	Err error
	// Since is when the failures began; zero when healthy.
	Since time.Time
}

// Healthy reports whether the feed's last read succeeded.
func (h FeedHealth) Healthy() bool { return h.Err == nil }

// Config is the policy an implementation enforces that the user configures.
type Config struct {
	// AgentsMaySetUrgent is the config's agents_may_set_urgent. When false,
	// only the user may change a ticket's Urgent flag.
	AgentsMaySetUrgent bool
}

// UserID names a person, as the ticketing system knows them. Eligibility
// needs a ticket to be assigned to the user slop-bot runs for.
type UserID string

// Ticket is what slop-bot needs of every ticket, whatever the system.
type Ticket struct {
	ID    ident.TicketID
	Title string
	Body  string
	// Status: see Status.
	Status Status
	// AssigneeID is blank when unassigned.
	AssigneeID UserID
	// BlockedBy lists the open blockers: those not done. A cancelled
	// blocker is open: the ticket stays blocked until a person decides.
	// Empty means nothing blocks it.
	BlockedBy []TicketRef
	// Agent is which harness, model and effort runs the ticket. Locking it
	// once an agent exists is slop-bot's state.db's job, not this one's:
	// another system may let it be edited upstream regardless.
	Agent AgentSpec
	// AutoMerge says whether the agent may merge without a person. Only the
	// user may set it.
	AutoMerge bool
	// Urgent puts the ticket in the urgent pool. UrgentReason is why, and
	// is always given when an agent set it.
	Urgent       bool
	UrgentReason string
	// Background marks work that runs only on spare capacity: it starts
	// after every other waiting ticket, and gives its place up to them. A
	// ticket is never both Urgent and Background.
	Background bool
	// PutOff is the user's "not now" to an agent-filed ticket no one has
	// taken: they have looked at it and it waits, so nothing needs to ask
	// them about it again. PutOffReason is why, when they said. Taking the
	// ticket up or finishing it clears both (DropPutOff).
	PutOff       bool
	PutOffReason string
	// Needs are the labels a machine must provide to claim the ticket, as
	// NormalLabels leaves them; empty runs anywhere. See Machine.
	Needs []string
	// CreatedBy is who filed it. For an agent, CreatedBy.Ticket is the
	// ticket that agent was working, which is also Parent.
	CreatedBy ident.Principal
	// Parent is the ticket whose agent filed this one; blank for the user's.
	Parent ident.TicketID
	// Repos are the repositories the work touches, the primary one first.
	Repos []string
	// Share is the public issue the ticket is shared as; zero when it isn't.
	Share Share
	// Comments, oldest first. Only Get fills them.
	Comments []Comment
	// Version is an opaque tag of the ticket's own fields (what Update and
	// Assign write), which changes whenever they do; compare it for
	// equality only. TicketChange.IfVersion takes it, so two people editing
	// one ticket can't silently overwrite each other.
	Version string
	// ClaimedBy is the machine working the ticket (Claim); blank when none
	// is.
	ClaimedBy ident.MachineID
	// ClaimedHost is that machine's name for people to read (Machine.Host),
	// as it gave it when it last claimed; blank when it gave none.
	ClaimedHost string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// AgentCreated reports whether an agent filed the ticket.
func (t *Ticket) AgentCreated() bool { return t.CreatedBy.Kind == ident.Agent }

// AgentSpec is which harness runs a ticket, on which model, at which
// effort. A blank field means a default: the config's default_harness; the
// config's harnesses.<name>.model, else the harness's own default model; the
// harness's own default effort.
type AgentSpec struct {
	Harness string
	Model   string
	Effort  string
}

// Share links a ticket to the issue it is shared as, for people who can't
// see the ticket. It is on the ticket, not kept by the machine that made
// the issue, so that two machines sharing one ticket don't make two.
type Share struct {
	// Project is the issue's repository, owner/name in lowercase.
	Project string
	// Issue is its number; 0 while the link is only reserved, which is done
	// before the issue is made.
	Issue int
	// Machine is the one that keeps the issue up to date.
	Machine ident.MachineID
}

// Shared reports whether there is a link, reserved or made.
func (s Share) Shared() bool { return s != Share{} }

// TicketRef is the other end of a blocker edge.
type TicketRef struct {
	ID     ident.TicketID
	Title  string
	Status Status
}

// Comment is one comment on a ticket.
type Comment struct {
	// ID is opaque, unique within the system.
	ID        string
	Ticket    ident.TicketID
	Author    ident.Principal
	Body      string
	CreatedAt time.Time
}

// NewTicket is a ticket to file.
type NewTicket struct {
	// Title is required.
	Title string
	Body  string
	// Status is the starting status: preparing (the default when blank) or
	// open. An agent's tickets always start preparing, so another agent
	// refines them first.
	Status Status
	// Assignee is the caller's call. For an agent's ticket the bot decides:
	// the bot's user when autonomy is on, blank (into the review stream)
	// when it is off.
	Assignee UserID
	Agent    AgentSpec
	// AutoMerge may be set only by the user. An agent's ticket inherits its
	// parent's AutoMerge, so it never has more merge rights than its
	// creator; an agent asking for it is refused.
	AutoMerge bool
	// Urgent and UrgentReason: an agent may set Urgent only when
	// Config.AgentsMaySetUrgent, and must then give a reason. The reason is
	// also posted as a comment.
	Urgent       bool
	UrgentReason string
	// Background: anyone may file a background ticket.
	Background bool
	// Needs: an agent may name capabilities, not a host (ErrHostPinUserOnly).
	// Its ticket inherits none of its parent's: what the parent's work
	// needed, or where it ran, says nothing of the follow-up's.
	Needs []string
	Repos []string
	// BlockedOn are blockers added with the ticket, owned by its creator as
	// if added with AddBlocker. A missing one files nothing.
	BlockedOn []ident.TicketID
	// Workflow, when set, files the ticket's team-workflow row in the same
	// write as the ticket. slop-bot always sets it inside the workflow; a
	// separate EnsureWorkflow call would leave a window where the scheduler
	// sees a task before its row exists. Only the user may file an epic; an
	// agent may file a task under its own ticket.
	Workflow *Workflow
}

// TicketChange is an edit; nil fields are left as they are.
type TicketChange struct {
	Title  *string
	Body   *string
	Status *Status
	// WithChildren is the caller's explicit choice to cancel an epic's open
	// children too; it is never implied.
	WithChildren bool
	// Dependents is the caller's explicit choice about the unfinished
	// tickets waiting on the one it cancels: without it such a change is
	// refused with a DependentsError. It goes only with cancelling. It is
	// left out of a request's digest when unset, so a write journalled
	// before there were decisions still matches when it is sent again.
	Dependents *DependentsDecision `json:",omitempty"`
	Agent      *AgentSpec
	// AutoMerge is user-only: an agent passing it at all is refused, even on
	// its own ticket and even to the value it has.
	AutoMerge *bool
	Urgent    *UrgentChange
	// Background may be cleared only by the user: an agent setting its own
	// work back to normal priority would take capacity the user kept for
	// feature work.
	Background *bool
	// PutOff is user-only: see Ticket.PutOff.
	PutOff *PutOffChange
	// Needs replaces them all. An agent's list must keep the host pins the
	// ticket has, and add none. The machine that holds the ticket's claim
	// keeps it; the change counts at the next claim.
	Needs *[]string
	Repos *[]string
	// Share is user-only, as it publishes the ticket. The zero Share unlinks
	// it. An issue another ticket has is refused with ErrIssueShared.
	Share *Share
	// IfStatus makes the change conditional: it applies only while the
	// ticket still has that status, checked in the same write, and is
	// refused with ErrStatusChanged otherwise. A caller acting on a status it
	// read earlier (the scheduler walking a ticket forward) uses it so it
	// never overwrites a move someone made in between.
	IfStatus *Status
	// IfAgent likewise makes the change conditional on the agent spec,
	// refused with ErrSpecChanged: a partial spec edit merged onto a spec
	// read earlier can't undo an edit made since.
	IfAgent *AgentSpec
	// IfShare likewise makes the change conditional on the link, refused
	// with ErrShareChanged: of two machines sharing one ticket, one reserves
	// the link and the other makes no issue.
	IfShare *Share
	// IfVersion makes the change conditional on the whole ticket being as
	// it was read (Ticket.Version), refused with ErrVersionChanged: an edit
	// made from a form a person filled in can't overwrite another made
	// since.
	IfVersion *string
	// Comment, when set, is posted with the change, in the same write: a
	// move can't land without the comment that explains it, nor the comment
	// without the move. It is judged as Comment judges one.
	Comment *string
	// ParentTicket and InWorkflow are set in-process by slop-bot for a
	// ticket in its team workflow, and never travel on the wire: a caller
	// across it could otherwise claim a parent's authority. Ticketing has
	// no other way to know the workflow, which only slop-bot keeps.
	//
	// ParentTicket is the workflow parent of the ticket, given for its
	// parent agent closing it: the only parent the parent-close rule
	// accepts. It is never authority on its own.
	ParentTicket ident.TicketID
	// InWorkflow holds the ticket to the workflow's rule that a ticket with
	// open blockers can't be marked done; outside the workflow, one whose
	// work is under way may be.
	InWorkflow bool
}

// DeleteOptions are the user's settings a delete is made under.
type DeleteOptions struct {
	// UnblockWaiting deletes a ticket others wait on, unblocking them as a
	// removed blocker would. Without it, such a delete is refused with
	// ErrWaitedOn.
	UnblockWaiting bool
}

// UrgentChange sets or clears the Urgent flag. Setting it records Reason;
// clearing it clears the stored reason.
type UrgentChange struct {
	Urgent bool
	Reason string
}

// PutOffChange puts a ticket off, for Reason if one is given, or, with
// PutOff false, takes that back.
type PutOffChange struct {
	PutOff bool
	Reason string
}

// Query narrows List. Zero fields match everything.
type Query struct {
	// Statuses matches any of them.
	Statuses []Status
	// Assignee matches that assignee; a pointer to "" matches unassigned.
	Assignee *UserID
	// Urgent matches the flag.
	Urgent *bool
	// Background matches the flag.
	Background *bool
	// AgentCreated matches who filed it: true for agents, false for the user.
	AgentCreated *bool

	// IDs matches any of them, so one List reads a known set of tickets. An
	// id that names no ticket matches nothing, not an error. Empty is no
	// filter.
	IDs []ident.TicketID
	// WithComments fills each ticket's Comments, oldest first, as Get does.
	WithComments bool

	// Limit caps the page; 0 leaves it to the system, which may return
	// every match at once. A system may also return fewer than Limit
	// before the last page. A negative one is ErrInvalid.
	Limit int
	// After continues from a page's Next, for the same filters.
	After PageToken
}

// PageToken is where List's next page starts. It is opaque: only the
// system that issued it reads it, and it is meaningful only with the query
// it came from.
type PageToken string

// TicketPage is one page of List.
type TicketPage struct {
	Tickets []*Ticket
	// Next continues the listing; blank on the last page. Paging is by
	// creation order, so a ticket filed meanwhile comes on a later page and
	// none comes twice.
	Next PageToken
}

// Lister is what ListAll reads from.
type Lister interface {
	List(ctx context.Context, q *Query) (*TicketPage, error)
}

// ListAll is every ticket matching q, reading page after page. q is left
// as it was.
func ListAll(ctx context.Context, l Lister, q *Query) ([]*Ticket, error) {
	var page Query
	if q != nil {
		page = *q
	}
	out := []*Ticket{}
	for {
		got, err := l.List(ctx, &page)
		if err != nil {
			return nil, err
		}
		out = append(out, got.Tickets...)
		if got.Next == "" {
			return out, nil
		}
		page.After = got.Next
	}
}

// BlockerSet is a ticket's blocker edges both ways.
type BlockerSet struct {
	// BlockedBy are the tickets this one waits on, done or not.
	BlockedBy []BlockerEdge
	// Blocks are the tickets waiting on this one.
	Blocks []BlockerEdge
}

// BlockerEdge is one edge, seen from the ticket it was asked about.
type BlockerEdge struct {
	// Ticket is the other end.
	Ticket TicketRef
	// AddedBy is who added the edge; an agent may remove only its own.
	AddedBy ident.Principal
}

// BlockerChange is a ticket after AddBlocker or RemoveBlocker, and whether
// anything changed: re-adding an edge that is there, or removing one that
// isn't, records nothing.
type BlockerChange struct {
	Ticket  *Ticket
	Changed bool
}
