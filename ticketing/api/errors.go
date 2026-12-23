// Package api is a tickets.TicketingSystem on the wire: the schema
// (proto, and gen from it), the conversions between its messages and the
// contract's types, the codes the contract's errors cross as, and which
// addresses may be spoken to in plain HTTP. The server (slop-tickets) and
// the client (package client) are both built on it, so neither can read a
// message or a code the other way round.
package api

import (
	"errors"
	"fmt"

	"connectrpc.com/connect"

	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var (
	// ErrUnauthenticated is a call without a token, or with one the server
	// doesn't know or has revoked.
	ErrUnauthenticated = errors.New("slop-tickets: the server doesn't accept this token")
	// ErrUnsupported is a call the server is too old for: a method or a
	// field it doesn't have.
	ErrUnsupported = errors.New("slop-tickets: the server is older than this client and must be upgraded first")
	// ErrInternal is the server failing. Its log has the detail, under the
	// request id the error names.
	ErrInternal = errors.New("slop-tickets: the server failed")
)

type code struct {
	err     error
	name    string
	connect connect.Code
}

// codes are the errors that keep their identity across the wire. An error
// crosses as the first it matches, so one that wraps another is before it.
var codes = []code{
	{tickets.ErrNotOnMachine, "not_on_machine", connect.CodePermissionDenied},
	{tickets.ErrOtherMachine, "other_machine", connect.CodePermissionDenied},
	{tickets.ErrAutoMergeUserOnly, "auto_merge_user_only", connect.CodePermissionDenied},
	{tickets.ErrUrgentNotAllowed, "urgent_not_allowed", connect.CodePermissionDenied},
	{tickets.ErrBackgroundUserOnly, "background_user_only", connect.CodePermissionDenied},
	{tickets.ErrUserOnly, "user_only", connect.CodePermissionDenied},
	{tickets.ErrNotEditable, "not_editable", connect.CodePermissionDenied},
	{tickets.ErrAutoMergeScopeLocked, "auto_merge_scope_locked", connect.CodePermissionDenied},
	{tickets.ErrStatusNotPermitted, "status_not_permitted", connect.CodePermissionDenied},
	{tickets.ErrBlockersNotEditable, "blockers_not_editable", connect.CodePermissionDenied},
	{tickets.ErrBlockerNotRemovable, "blocker_not_removable", connect.CodePermissionDenied},
	{tickets.ErrHostPinUserOnly, "host_pin_user_only", connect.CodePermissionDenied},
	{tickets.ErrNotPermitted, "not_permitted", connect.CodePermissionDenied},
	{tickets.ErrUrgentReasonRequired, "urgent_reason_required", connect.CodeInvalidArgument},
	{tickets.ErrUrgentAndBackground, "urgent_and_background", connect.CodeInvalidArgument},
	{tickets.ErrRequestReused, "request_reused", connect.CodeInvalidArgument},
	{tickets.ErrInvalid, "invalid", connect.CodeInvalidArgument},
	{tickets.ErrInvalidPrincipal, "invalid_principal", connect.CodeInvalidArgument},
	{tickets.ErrInvalidCursor, "invalid_cursor", connect.CodeOutOfRange},
	{tickets.ErrNotFound, "not_found", connect.CodeNotFound},
	{tickets.ErrInvalidTransition, "invalid_transition", connect.CodeFailedPrecondition},
	{tickets.ErrWorkflowRefused, "workflow_refused", connect.CodeFailedPrecondition},
	{tickets.ErrCycle, "cycle", connect.CodeFailedPrecondition},
	{tickets.ErrBlocked, "blocked", connect.CodeFailedPrecondition},
	{tickets.ErrWaitedOn, "waited_on", connect.CodeFailedPrecondition},
	{tickets.ErrStatusChanged, "status_changed", connect.CodeAborted},
	{tickets.ErrSpecChanged, "spec_changed", connect.CodeAborted},
	{tickets.ErrVersionChanged, "version_changed", connect.CodeAborted},
	{tickets.ErrClaimed, "claimed", connect.CodeFailedPrecondition},
	{tickets.ErrUnmetNeeds, "unmet_needs", connect.CodeFailedPrecondition},
	{ErrUnauthenticated, "unauthenticated", connect.CodeUnauthenticated},
	{ErrUnsupported, "unsupported", connect.CodeUnimplemented},
}

var internal = code{ErrInternal, "internal", connect.CodeInternal}

// Refusal reports whether err is one the caller is told as it is, rather
// than the server failing.
func Refusal(err error) bool { return codeOf(err).err != ErrInternal }

func codeOf(err error) *code {
	for i := range codes {
		if errors.Is(err, codes[i].err) {
			return &codes[i]
		}
	}
	return &internal
}

// EncodeError is err as the server answers it. What failed inside the
// server stays there, for its log.
func EncodeError(err error, requestID string) *connect.Error {
	c := codeOf(err)
	if c == &internal {
		err = fmt.Errorf("%w (request %s)", ErrInternal, requestID)
	}
	out := connect.NewError(c.connect, err)
	if d, derr := connect.NewErrorDetail(&pb.ErrorDetail{Code: c.name, RequestId: requestID}); derr == nil {
		out.AddDetail(d)
	}
	return out
}

// remoteError is an error the server answered: its words, and the error it
// stands for here.
type remoteError struct {
	message string
	is      error
}

func (e *remoteError) Error() string { return e.message }
func (e *remoteError) Unwrap() error { return e.is }

// DecodeError is the error a server's answer stands for. answered is false
// when err isn't an answer of the server's: the call never got to it, or
// its reply never came back.
func DecodeError(err error) (decoded error, answered bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) || !connect.IsWireError(ce) {
		return err, false
	}
	for _, d := range ce.Details() {
		m, derr := d.Value()
		detail, ok := m.(*pb.ErrorDetail)
		if derr != nil || !ok {
			continue
		}
		for i := range codes {
			if codes[i].name == detail.Code {
				return &remoteError{message: ce.Message(), is: codes[i].err}, true
			}
		}
		if detail.Code == internal.name {
			return &remoteError{message: ce.Message(), is: ErrInternal}, true
		}
		// A newer server's refusal, which this build has no error for.
		return fmt.Errorf("slop-tickets: %s: %s", detail.Code, ce.Message()), true
	}
	if ce.Code() == connect.CodeUnimplemented {
		// Connect's own answer for a method the server doesn't have.
		return fmt.Errorf("%w (%s)", ErrUnsupported, ce.Message()), true
	}
	return err, false
}
