package management

import (
	"errors"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func result[T any](out *T, err error) (*T, error) {
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

// dependentsMessage names what waits on a ticket whose cancellation was refused
// for want of a choice.
func dependentsMessage(e *tickets.DependentsError, restSaved bool) string {
	waits := make([]string, len(e.Dependents))
	for i, d := range e.Dependents {
		waits[i] = "#" + string(d.Ticket.ID) + " waits on #" + string(d.WaitsOn)
	}
	saved := "Nothing was saved."
	if restSaved {
		saved = "The rest of your edit was saved, but the ticket wasn't cancelled."
	}
	return "Unfinished tickets wait on this: " + strings.Join(waits, ", ") + ". " + saved + " Refresh and choose what they do."
}

// Backend errors may include private config, paths and forge responses.
func rpcError(err error) error {
	// What it quotes is the user's own ticket, which they have to reword.
	if private := (*sharing.PrivateError)(nil); errors.As(err, &private) {
		return connect.NewError(connect.CodeFailedPrecondition, private.Error())
	}
	if waiting := (*tickets.DependentsError)(nil); errors.As(err, &waiting) {
		return connect.NewError(connect.CodeFailedPrecondition, dependentsMessage(waiting, errors.Is(err, ticketsvc.ErrRestSaved)))
	}
	for _, entry := range []struct {
		match   error
		code    connect.Code
		message string
	}{
		{backends.ErrPartialWrite, connect.CodeAlreadyExists, "Remote write accepted but incomplete. Check the issue before submitting again."},
		{tickets.ErrOutcomeUnknown, connect.CodeAlreadyExists, "The ticket server didn't answer, so this may have been saved. Check before submitting again."},
		{ticketapi.ErrUnsupported, connect.CodeUnimplemented, "The ticket server is older than this host. Nothing was saved. Upgrade it first."},
		{tickets.ErrUnreachable, connect.CodeUnavailable, "The ticket server can't be reached. Nothing was saved. Try again once it is back."},
		{sharing.ErrServerOld, connect.CodeFailedPrecondition, "The ticket server is too old to share tickets. Upgrade it first. Nothing was published."},
		{sharing.ErrPrivateRepo, connect.CodeFailedPrecondition, "The ticket's repository is private. Say so to share with the people who can read it."},
		{sharing.ErrShared, connect.CodeFailedPrecondition, "This ticket is shared already. Refresh it."},
		{tickets.ErrIssueShared, connect.CodeFailedPrecondition, "Another ticket is shared as this issue."},
		{sharing.ErrIsIssue, connect.CodeFailedPrecondition, "This ticket is a GitHub issue already."},
		{sharing.ErrChanged, connect.CodeAborted, "The ticket changed since the preview. Look at it again."},
		{tickets.ErrShareChanged, connect.CodeAborted, "The ticket was shared or unshared meanwhile. Refresh it."},
		{sharing.ErrNotShareable, connect.CodeFailedPrecondition, "This can't be shared. Check that the ticket's first repository is on GitHub with issues turned on, and the issue number. The CLI says more."},
		{githubapi.ErrNotFound, connect.CodeNotFound, "GitHub has no such repository or issue that this machine may see."},
		{githubapi.ErrRefused, connect.CodeFailedPrecondition, "GitHub refused this. Nothing was shared. The CLI says why."},
		{hosts.ErrElsewhere, connect.CodeFailedPrecondition, "Another host works this ticket. Do this there."},
		{tickets.ErrClaimed, connect.CodeFailedPrecondition, "Another host works this ticket. Do this there."},
		{tickets.ErrCycle, connect.CodeFailedPrecondition, "This dependency would create a cycle."},
		{tickets.ErrNotFound, connect.CodeNotFound, "Ticket or blocker not found."},
		{tickets.ErrNotPermitted, connect.CodePermissionDenied, "Action not permitted. Resolve discussions in the inbox."},
		{tickets.ErrInvalidTransition, connect.CodeFailedPrecondition, "This status change is unavailable."},
		{tickets.ErrUrgentAndBackground, connect.CodeInvalidArgument, "Urgent tickets cannot run in the background."},
		{tickets.ErrNotPutOffable, connect.CodeFailedPrecondition, "Only an agent-filed ticket no one has taken can be put off."},
		{tickets.ErrInvalid, connect.CodeInvalidArgument, "Check the title, comment, status, needs and repository selection."},
		{agentspec.ErrInvalid, connect.CodeInvalidArgument, "Check the harness and its supported effort levels."},
		{liveconfig.ErrNotLoaded, connect.CodeFailedPrecondition, "This harness is unavailable. Choose a loaded harness."},
		{agents.ErrHarnessHeld, connect.CodeFailedPrecondition, "Plan limits prevent this handover."},
		{agents.ErrSameSpec, connect.CodeInvalidArgument, "Choose a different harness, model or effort."},
		{agents.ErrNotMovable, connect.CodeFailedPrecondition, "This agent cannot hand over now. Refresh the ticket."},
		{agents.ErrNoLiveAgent, connect.CodeFailedPrecondition, "The agent has ended. Edit the ticket instead."},
		{ticketsvc.ErrAgentLive, connect.CodeFailedPrecondition, "Use handover to change a running agent."},
		{config.ErrInvalidOverride, connect.CodeInvalidArgument, "Check pool limits. Live capacity must cover active slots."},
		{config.ErrInvalidSwitchOverride, connect.CodeInvalidArgument, "That isn't a setting this page can change."},
		{state.ErrUnconfirmed, connect.CodeAlreadyExists, "Submission unconfirmed. Check the queue or issue before submitting again."},
	} {
		if errors.Is(err, entry.match) {
			return connect.NewError(entry.code, entry.message)
		}
	}
	if errors.Is(err, state.ErrConflict) || errors.Is(err, tickets.ErrVersionChanged) || errors.Is(err, tickets.ErrStatusChanged) || errors.Is(err, tickets.ErrSpecChanged) {
		return connect.NewError(connect.CodeAborted, "state changed or request ID reused. Refresh before trying again")
	}
	return connect.NewError(connect.CodeUnavailable, "change unconfirmed. Check the current state before submitting again")
}
