package daemon

import (
	"errors"
	"net/http"
	"sync"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/debt"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/hosts"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The daemon's own refusals.
var (
	// errNoAgent is a transcript or watch target that names no agent, and
	// no ticket that has had one.
	errNoAgent = errors.New("no agent with that id, and no ticket that has had one")
	// errNoHookRoute is a hook for a session no conversation drives: one
	// that outlived its daemon, before the next adopts it.
	errNoHookRoute = errors.New("daemon: no conversation for the session")
	// errNotYourSession is a hook relayed by an agent for another's session.
	errNotYourSession = errors.New("daemon: the session isn't the calling agent's")
	errHubClosed      = errors.New("daemon: the hook hub has stopped")
	// errNotTheTUI is a pid reported as an attach's TUI that isn't the
	// reporting CLI's child: the daemon would signal it at a hang-up.
	errNotTheTUI = errors.New("daemon: that pid isn't the attaching CLI's child")
	// errBadAskID is an ask id that isn't one.
	errBadAskID = errors.New("daemon: not an ask id")
)

// ErrorCodes is every refusal the API answers with, for the daemon to code
// its errors by and the CLI to turn codes back into sentinels. An error
// wrapping another comes before it: the first match is the code.
var ErrorCodes = sync.OnceValue(func() *control.Errors {
	return control.NewErrors(
		// The ticket server. A 5xx: it is nothing the caller did.
		control.ErrorCode{Err: tickets.ErrOutcomeUnknown, Code: "ticket_outcome_unknown", Status: http.StatusServiceUnavailable},
		control.ErrorCode{Err: tickets.ErrUnreachable, Code: "tickets_unreachable", Status: http.StatusServiceUnavailable},
		control.ErrorCode{Err: ticketapi.ErrUnsupported, Code: "ticket_server_too_old", Status: http.StatusNotImplemented},
		control.ErrorCode{Err: tickets.ErrNotOnMachine, Code: "ticket_not_on_machine", Status: http.StatusConflict},
		control.ErrorCode{Err: hosts.ErrElsewhere, Code: "ticket_elsewhere", Status: http.StatusConflict},

		// Sharing a ticket.
		control.ErrorCode{Err: sharing.ErrServerOld, Code: "share_server_old", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrPrivate, Code: "share_private_text", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrPrivateRepo, Code: "share_private_repo", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrShared, Code: "already_shared", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrIssueShared, Code: "issue_shared", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrIsIssue, Code: "share_is_issue", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrChanged, Code: "share_changed", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrShareChanged, Code: "share_link_changed", Status: http.StatusConflict},
		control.ErrorCode{Err: sharing.ErrNotShareable, Code: "not_shareable", Status: http.StatusConflict},
		control.ErrorCode{Err: githubapi.ErrRefused, Code: "github_refused", Status: http.StatusBadGateway},

		// The ticket rules. ErrUserOnly wraps ErrNotPermitted.
		control.ErrorCode{Err: tickets.ErrUserOnly, Code: "ticket_user_only", Status: http.StatusForbidden},
		control.ErrorCode{Err: tickets.ErrNotPermitted, Code: "ticket_not_permitted", Status: http.StatusForbidden},
		control.ErrorCode{Err: tickets.ErrNotFound, Code: "ticket_not_found", Status: http.StatusNotFound},
		control.ErrorCode{Err: tickets.ErrCycle, Code: "blocker_cycle", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrBlocked, Code: "ticket_blocked", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrInvalidTransition, Code: "invalid_transition", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrWorkflowRefused, Code: "workflow_refused", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrNeedsDependentsDecision, Code: "needs_dependents_decision", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrStatusChanged, Code: "status_changed", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrSpecChanged, Code: "spec_changed", Status: http.StatusConflict},
		control.ErrorCode{Err: tickets.ErrInvalid, Code: "ticket_invalid", Status: http.StatusBadRequest},
		control.ErrorCode{Err: agentspec.ErrInvalid, Code: "spec_invalid", Status: http.StatusBadRequest},
		// The safe deletion settings' refusals, which the pages explain.
		control.ErrorCode{Err: tickets.ErrWaitedOn, Code: "ticket_waited_on", Status: http.StatusConflict},
		control.ErrorCode{Err: ticketsvc.ErrGitHubBacked, Code: "ticket_github_backed", Status: http.StatusConflict},
		control.ErrorCode{Err: ticketsvc.ErrAgentLive, Code: "agent_live", Status: http.StatusConflict},
		control.ErrorCode{Err: ticketsvc.ErrBudget, Code: "budget_used_up", Status: http.StatusTooManyRequests},

		control.ErrorCode{Err: artifact.ErrScope, Code: "artifact_scope", Status: http.StatusForbidden},
		control.ErrorCode{Err: artifact.ErrInvalid, Code: "artifact_invalid", Status: http.StatusBadRequest},
		control.ErrorCode{Err: artifact.ErrMissing, Code: "artifact_missing", Status: http.StatusNotFound},
		control.ErrorCode{Err: artifact.ErrQuota, Code: "artifact_quota", Status: http.StatusRequestEntityTooLarge},

		// The tech-debt log. Its state errors wrap state.ErrNotFound and
		// state.ErrConflict, so they come first.
		control.ErrorCode{Err: debt.ErrDisabled, Code: "debt_disabled", Status: http.StatusForbidden},
		control.ErrorCode{Err: debt.ErrInvalid, Code: "debt_invalid", Status: http.StatusBadRequest},
		control.ErrorCode{Err: state.ErrNoDebt, Code: "debt_not_found", Status: http.StatusNotFound},
		control.ErrorCode{Err: state.ErrDebtClosed, Code: "debt_closed", Status: http.StatusConflict},
		control.ErrorCode{Err: state.ErrDebtLinked, Code: "debt_linked", Status: http.StatusConflict},

		// The agents' verbs and messaging. ErrStopping wraps ErrNoLiveAgent:
		// a 5xx, so the attached CLI retries its hand-back against the next
		// daemon.
		// ErrHostDraining comes with ErrNoLiveAgent, and says more.
		control.ErrorCode{Err: agents.ErrHostDraining, Code: "host_draining", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrLeavingHost, Code: "leaving_host", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotAssigned, Code: "not_assigned", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrDrainTimeout, Code: "drain_timeout", Status: http.StatusBadRequest},
		control.ErrorCode{Err: agents.ErrStopping, Code: "stopping", Status: http.StatusServiceUnavailable},
		control.ErrorCode{Err: agents.ErrUnknownTarget, Code: "unknown_target", Status: http.StatusNotFound},
		control.ErrorCode{Err: agents.ErrNoLiveAgent, Code: "no_live_agent", Status: http.StatusNotFound},
		control.ErrorCode{Err: agents.ErrLoopGuard, Code: "loop_guard", Status: http.StatusTooManyRequests},
		control.ErrorCode{Err: agents.ErrUserOnly, Code: "user_only", Status: http.StatusForbidden},
		control.ErrorCode{Err: agents.ErrNotYourTicket, Code: "not_your_ticket", Status: http.StatusForbidden},
		control.ErrorCode{Err: agents.ErrHasAutoMerge, Code: "has_auto_merge", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrTicketEnded, Code: "ticket_ended", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotInDiscussion, Code: "not_in_discussion", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotInReview, Code: "not_in_review", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotYourRole, Code: "not_your_role", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrWorkflowOff, Code: "workflow_off", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNoWorkflow, Code: "no_workflow", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrUnknownAction, Code: "unknown_review_action", Status: http.StatusBadRequest},
		control.ErrorCode{Err: agents.ErrCantFinish, Code: "cant_finish", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotPending, Code: "not_pending", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrHarnessHeld, Code: "harness_held", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNotMovable, Code: "not_movable", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrStaysHere, Code: "stays_here", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrSameSpec, Code: "same_spec", Status: http.StatusConflict},
		control.ErrorCode{Err: state.ErrNoAsk, Code: "no_ask", Status: http.StatusNotFound},
		control.ErrorCode{Err: errBadAskID, Code: "bad_ask_id", Status: http.StatusBadRequest},
		control.ErrorCode{Err: reviews.ErrMismatch, Code: "review_mismatch", Status: http.StatusConflict},

		// Attach.
		control.ErrorCode{Err: agents.ErrNotAttached, Code: "not_attached", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNoHandOver, Code: "no_hand_over", Status: http.StatusConflict},
		control.ErrorCode{Err: errNotTheTUI, Code: "not_the_tui", Status: http.StatusBadRequest},
		control.ErrorCode{Err: state.ErrEnded, Code: "agent_ended", Status: http.StatusConflict},
		control.ErrorCode{Err: state.ErrConflict, Code: "conflict", Status: http.StatusConflict},

		// The concurrency overrides.
		control.ErrorCode{Err: config.ErrInvalidOverride, Code: "concurrency_invalid", Status: http.StatusBadRequest},
		control.ErrorCode{Err: config.ErrInvalidSwitchOverride, Code: "setting_invalid", Status: http.StatusBadRequest},

		// The default harness, and reloads.
		control.ErrorCode{Err: config.ErrUnknownHarness, Code: "unknown_harness", Status: http.StatusBadRequest},
		control.ErrorCode{Err: liveconfig.ErrNotLoaded, Code: "harness_not_loaded", Status: http.StatusConflict},
		control.ErrorCode{Err: config.ErrInvalidReload, Code: "config_invalid", Status: http.StatusBadRequest},
		control.ErrorCode{Err: liveconfig.ErrRefused, Code: "reload_refused", Status: http.StatusConflict},
		control.ErrorCode{Err: errNoReload, Code: "no_reload", Status: http.StatusNotImplemented},

		// Observing and worktrees.
		control.ErrorCode{Err: errNoAgent, Code: "no_agent", Status: http.StatusNotFound},
		control.ErrorCode{Err: transcript.ErrNotFound, Code: "no_transcript", Status: http.StatusNotFound},
		// The events after the cursor were pruned: start again from "now".
		control.ErrorCode{Err: state.ErrCursorPruned, Code: "cursor_pruned", Status: http.StatusGone},
		control.ErrorCode{Err: agents.ErrWorktreesInUse, Code: "worktrees_in_use", Status: http.StatusConflict},
		control.ErrorCode{Err: agents.ErrNoWorktrees, Code: "no_worktrees", Status: http.StatusNotFound},

		// The TUI hook relay.
		control.ErrorCode{Err: errNoHookRoute, Code: "no_hook_route", Status: http.StatusNotFound},
		control.ErrorCode{Err: errNotYourSession, Code: "not_your_session", Status: http.StatusForbidden},
		control.ErrorCode{Err: errHubClosed, Code: "hook_hub_closed", Status: http.StatusServiceUnavailable},
	).Quiet(agents.ErrAgentFinishing)
})
