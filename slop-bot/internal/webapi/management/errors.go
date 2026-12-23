package management

import (
	"errors"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func result[T any](out *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, rpcError(err)
	}
	return connect.NewResponse(out), nil
}

// Backend errors may include private config, paths and forge responses.
func rpcError(err error) error {
	for _, entry := range []struct {
		match   error
		code    connect.Code
		message string
	}{
		{backends.ErrPartialWrite, connect.CodeAlreadyExists, "Remote write accepted but incomplete. Check the issue before submitting again."},
		{tickets.ErrOutcomeUnknown, connect.CodeAlreadyExists, "The ticket server didn't answer, so this may have been saved. Check before submitting again."},
		{ticketapi.ErrUnsupported, connect.CodeUnimplemented, "The ticket server is older than this host. Nothing was saved. Upgrade it first."},
		{tickets.ErrUnreachable, connect.CodeUnavailable, "The ticket server can't be reached. Nothing was saved. Try again once it is back."},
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
		{config.ErrInvalidDeletionOverride, connect.CodeInvalidArgument, "That isn't a safe deletion setting."},
		{state.ErrUnconfirmed, connect.CodeAlreadyExists, "Submission unconfirmed. Check the queue or issue before submitting again."},
	} {
		if errors.Is(err, entry.match) {
			return connect.NewError(entry.code, errors.New(entry.message))
		}
	}
	if errors.Is(err, state.ErrConflict) || errors.Is(err, tickets.ErrVersionChanged) || errors.Is(err, tickets.ErrStatusChanged) || errors.Is(err, tickets.ErrSpecChanged) {
		return connect.NewError(connect.CodeAborted, errors.New("state changed or request ID reused. Refresh before trying again"))
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("change unconfirmed. Check the current state before submitting again"))
}
