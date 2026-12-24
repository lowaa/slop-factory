package tickets

import (
	"fmt"
	"slices"
	"strings"
)

// The event policy: what each write puts on the feed, and the comments a
// system writes itself. Every implementation follows it by calling these,
// inside the write they describe, so the feed means the same whichever
// system is behind it; the conformance suite checks the outcome.
//
// Per write, in this order within it:
//
//   - Create: EventCreated, then, for each BlockedOn edge, what AddBlocker
//     records. A consumer hears of a ticket before anything about it. An
//     urgent reason is also posted as UrgentComment.
//   - Update: UpdateEvent, then, when BlockerOpenChanged, for each ticket
//     waiting on this one, EventBlockersChanged and, if Unblocked,
//     EventUnblocked. A new urgent reason (UrgentNews) is posted as
//     UrgentComment. A cancellation whose decision lifts edges (Lifts)
//     records after that, for each waiting ticket, UnblockedOnComment per
//     edge, BlockedOnComment when it now waits on a replacement, then one
//     EventBlockersChanged and, if Unblocked, EventUnblocked: a replacement
//     never shows the ticket unblocked in between.
//   - Assign: EventAssigned, when the assignee changed. Taking the ticket
//     clears its PutOff (DropPutOff).
//   - Comment: EventCommented.
//   - AddBlocker, for a new edge: BlockedOnComment and EventBlockersChanged.
//   - RemoveBlocker, for an edge there was: UnblockedOnComment and
//     EventBlockersChanged, then EventUnblocked if RemovalMayUnblock and
//     Unblocked.
//   - Claim: nothing (see TicketingSystem.Claim).
//   - Release, for a claim there was: EventReleased.
//
// A write that changes nothing (SameEditable, a re-added edge, an
// unchanged assignee) records nothing, and nor does a refused one.

// OpenBlocker reports whether a blocker in status s holds up the tickets
// waiting on it: anything not done. A cancelled blocker is open, so the
// ticket stays blocked until a person decides what it should wait on
// instead.
func OpenBlocker(s Status) bool { return s != StatusDone }

// ApplyChange is cur with change applied, cur left as it is. Only the
// fields Update writes change: Version and UpdatedAt are the system's.
func ApplyChange(cur *Ticket, change *TicketChange) *Ticket {
	next := *cur
	if change.Title != nil {
		next.Title = *change.Title
	}
	if change.Body != nil {
		next.Body = *change.Body
	}
	if change.Status != nil {
		next.Status = *change.Status
	}
	if change.Agent != nil {
		next.Agent = *change.Agent
	}
	if change.AutoMerge != nil {
		next.AutoMerge = *change.AutoMerge
	}
	if change.Urgent != nil {
		next.Urgent = change.Urgent.Urgent
		next.UrgentReason = UrgentReason(change.Urgent.Urgent, change.Urgent.Reason)
	}
	if change.Background != nil {
		next.Background = *change.Background
	}
	if change.Needs != nil {
		next.Needs = NormalLabels(*change.Needs)
	}
	if change.Repos != nil {
		next.Repos = slices.Clone(*change.Repos)
	}
	if change.Share != nil {
		next.Share = *change.Share
	}
	if change.PutOff != nil {
		next.PutOff, next.PutOffReason = change.PutOff.PutOff, strings.TrimSpace(change.PutOff.Reason)
	}
	DropPutOff(&next)
	return &next
}

// DropPutOff clears t's PutOff once someone has taken it or it has finished:
// what was put off was deciding on it, and that is now decided. Unassigned or
// reopened later, it is a new decision.
func DropPutOff(t *Ticket) {
	if t.AssigneeID != "" || t.Status.Terminal() {
		t.PutOff, t.PutOffReason = false, ""
	}
}

// SameEditable reports whether a and b agree on everything Update writes.
// An Update between them changes nothing, so records nothing: no event,
// no new Version.
func SameEditable(a, b *Ticket) bool {
	return a.Title == b.Title && a.Body == b.Body && a.Status == b.Status && a.Agent == b.Agent &&
		a.AutoMerge == b.AutoMerge && a.Urgent == b.Urgent && a.UrgentReason == b.UrgentReason &&
		a.Background == b.Background && a.Share == b.Share && a.PutOff == b.PutOff && a.PutOffReason == b.PutOffReason && slices.Equal(a.Needs, b.Needs) &&
		slices.Equal(a.Repos, b.Repos)
}

// UpdateEvent is the event an Update records on its own ticket: one write
// is one event, the change's when it changed anything, else its comment's
// when it had one (a retried move), else none (ok is false).
func UpdateEvent(changed, commented bool) (kind EventKind, ok bool) {
	switch {
	case changed:
		return EventUpdated, true
	case commented:
		return EventCommented, true
	}
	return "", false
}

// UrgentNews reports whether an Update from cur to next sets an urgent
// reason the ticket didn't have, which is posted as UrgentComment in the
// same write so the user sees why.
func UrgentNews(cur, next *Ticket) bool {
	return next.Urgent && next.UrgentReason != "" && (!cur.Urgent || cur.UrgentReason != next.UrgentReason)
}

// BlockerOpenChanged reports whether an Update from cur to next changes
// whether the ticket holds up those waiting on it: it finished, or was
// reopened. Each waiting ticket's open blockers changed.
func BlockerOpenChanged(cur, next *Ticket) bool {
	return OpenBlocker(cur.Status) != OpenBlocker(next.Status)
}

// Unblocked reports whether t, whose open blockers just changed, is now
// free to be worked: none left, and not itself done or cancelled, since a
// finished ticket has nothing left to schedule.
func Unblocked(t *Ticket) bool { return len(t.BlockedBy) == 0 && !t.Status.Terminal() }

// RemovalMayUnblock reports whether lifting an edge to blocker can unblock
// the ticket: one to a done blocker held nothing up.
func RemovalMayUnblock(blocker *Ticket) bool { return OpenBlocker(blocker.Status) }

// UrgentComment is the comment recording an urgent reason.
func UrgentComment(reason string) string { return "Marked urgent: " + reason }

// BlockedOnComment is the comment recording a new edge, on the ticket that
// now waits, as whoever added it.
func BlockedOnComment(blocker *Ticket) string {
	return fmt.Sprintf("Blocked on #%s: %s", blocker.ID, blocker.Title)
}

// UnblockedOnComment is the comment recording a lifted edge.
func UnblockedOnComment(blocker *Ticket) string {
	return fmt.Sprintf("No longer blocked on #%s: %s", blocker.ID, blocker.Title)
}
