// Package api is a tickets.TicketingSystem on the wire: the schema
// (proto, and gen from it), the conversions between its messages and the
// contract's types, the codes the contract's errors cross as, and which
// addresses may be spoken to in plain HTTP. The server (slop-tickets) and
// the client (package client) are both built on it, so neither can read a
// message or a code the other way round.
package api

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/lowaa/go-server-kit/web/rpc"
	rpcv1 "github.com/lowaa/go-server-kit/web/rpc/gen/serverkit/rpc/v1"
	"google.golang.org/protobuf/proto"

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

func refusal(err error, name string, code connect.Code) rpc.ErrorCode {
	return rpc.ErrorCode{Err: err, Code: name, Connect: code}
}

// codes are the errors that keep their identity across the wire. An error
// crosses as the first it matches, so one that wraps another is before it.
var codes = []rpc.ErrorCode{
	refusal(tickets.ErrNotOnMachine, "not_on_machine", connect.CodePermissionDenied),
	refusal(tickets.ErrOtherMachine, "other_machine", connect.CodePermissionDenied),
	refusal(tickets.ErrAutoMergeUserOnly, "auto_merge_user_only", connect.CodePermissionDenied),
	refusal(tickets.ErrUrgentNotAllowed, "urgent_not_allowed", connect.CodePermissionDenied),
	refusal(tickets.ErrShareUserOnly, "share_user_only", connect.CodePermissionDenied),
	refusal(tickets.ErrBackgroundUserOnly, "background_user_only", connect.CodePermissionDenied),
	refusal(tickets.ErrUserOnly, "user_only", connect.CodePermissionDenied),
	refusal(tickets.ErrNotEditable, "not_editable", connect.CodePermissionDenied),
	refusal(tickets.ErrAutoMergeScopeLocked, "auto_merge_scope_locked", connect.CodePermissionDenied),
	refusal(tickets.ErrStatusNotPermitted, "status_not_permitted", connect.CodePermissionDenied),
	refusal(tickets.ErrBlockersNotEditable, "blockers_not_editable", connect.CodePermissionDenied),
	refusal(tickets.ErrBlockerNotRemovable, "blocker_not_removable", connect.CodePermissionDenied),
	refusal(tickets.ErrHostPinUserOnly, "host_pin_user_only", connect.CodePermissionDenied),
	refusal(tickets.ErrNotPermitted, "not_permitted", connect.CodePermissionDenied),
	refusal(tickets.ErrUrgentReasonRequired, "urgent_reason_required", connect.CodeInvalidArgument),
	refusal(tickets.ErrUrgentAndBackground, "urgent_and_background", connect.CodeInvalidArgument),
	refusal(tickets.ErrNotPutOffable, "not_put_offable", connect.CodeInvalidArgument),
	refusal(tickets.ErrRequestReused, "request_reused", connect.CodeInvalidArgument),
	refusal(tickets.ErrInvalid, "invalid", connect.CodeInvalidArgument),
	refusal(tickets.ErrInvalidPrincipal, "invalid_principal", connect.CodeInvalidArgument),
	refusal(tickets.ErrInvalidCursor, "invalid_cursor", connect.CodeOutOfRange),
	refusal(tickets.ErrNotFound, "not_found", connect.CodeNotFound),
	refusal(tickets.ErrInvalidTransition, "invalid_transition", connect.CodeFailedPrecondition),
	refusal(tickets.ErrWorkflowRefused, "workflow_refused", connect.CodeFailedPrecondition),
	refusal(tickets.ErrCycle, "cycle", connect.CodeFailedPrecondition),
	refusal(tickets.ErrBlocked, "blocked", connect.CodeFailedPrecondition),
	refusal(tickets.ErrWaitedOn, "waited_on", connect.CodeFailedPrecondition),
	refusal(tickets.ErrNeedsDependentsDecision, "needs_dependents_decision", connect.CodeFailedPrecondition),
	refusal(tickets.ErrStatusChanged, "status_changed", connect.CodeAborted),
	refusal(tickets.ErrSpecChanged, "spec_changed", connect.CodeAborted),
	refusal(tickets.ErrShareChanged, "share_changed", connect.CodeAborted),
	refusal(tickets.ErrIssueShared, "issue_shared", connect.CodeFailedPrecondition),
	refusal(tickets.ErrVersionChanged, "version_changed", connect.CodeAborted),
	refusal(tickets.ErrClaimed, "claimed", connect.CodeFailedPrecondition),
	refusal(tickets.ErrUnmetNeeds, "unmet_needs", connect.CodeFailedPrecondition),
	refusal(ErrUnauthenticated, "unauthenticated", connect.CodeUnauthenticated),
	refusal(ErrUnsupported, "unsupported", connect.CodeUnimplemented),
	internal,
}

var internal = refusal(ErrInternal, "internal", connect.CodeInternal)

// Errors are the codes as a client reads them.
var Errors = rpc.NewErrors(codes...)

// asIs are the kit's errors that say the call never got to a handler, or
// ran out of time in one. Builds on Connect v1 take an error without their
// detail for no answer, which is what these are to them.
var asIs = []error{rpc.ErrTooLarge, rpc.ErrUnreadable, rpc.ErrTimeout, rpc.ErrCanceled, rpc.ErrStopping}

// Refuse is err as the server answers it: what failed inside the server
// stays there, for its log.
//
// It carries this schema's ErrorDetail, the only one that builds on Connect
// v1 read. Once no host runs one, the server can give Errors to the kit
// instead of calling this, and ReadDetail can go in a release after that.
func Refuse(err error, requestID string) error {
	switch {
	case errors.Is(err, rpc.ErrUnauthenticated):
		err = ErrUnauthenticated
	case errors.Is(err, rpc.ErrUnknownField):
		err = fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	for _, own := range asIs {
		if errors.Is(err, own) {
			return err
		}
	}
	for i := range codes {
		if c := &codes[i]; errors.Is(err, c.Err) {
			if e := (*tickets.DependentsError)(nil); errors.As(err, &e) {
				return detailed(c, err.Error(), requestID, encodeDependents(e))
			}
			return detailed(c, err.Error(), requestID)
		}
	}
	// The kit sends the first, and logs both.
	return fmt.Errorf("%w: %w", detailed(&internal, fmt.Sprintf("%v (request %s)", ErrInternal, requestID), requestID), err)
}

func detailed(c *rpc.ErrorCode, text, requestID string, more ...proto.Message) *connect.Error {
	out := connect.NewError(c.Connect, text)
	for _, m := range append([]proto.Message{&pb.ErrorDetail{Code: c.Code, RequestId: requestID}}, more...) {
		if d, err := connectproto.NewErrorDetail(m); err == nil {
			out = out.WithDetail(d)
		}
	}
	return out
}

var (
	ownDetail = string((*pb.ErrorDetail)(nil).ProtoReflect().Descriptor().FullName())
	kitDetail = string((*rpcv1.ErrorDetail)(nil).ProtoReflect().Descriptor().FullName())
	// waitingDetail goes beside either.
	waitingDetail = string((*pb.CancelDependents)(nil).ProtoReflect().Descriptor().FullName())
)

// waitedOn is a server's answer, in its words, that is also what it carries.
type waitedOn struct {
	error
	waiting *tickets.DependentsError
}

func (e *waitedOn) Unwrap() []error { return []error{e.error, e.waiting} }

// ReadDependents is err, a server's answer, as the tickets.DependentsError it
// carries, if it does.
func ReadDependents(err error) error {
	if ce := (*connect.Error)(nil); errors.As(err, &ce) {
		for _, d := range ce.Details() {
			if m, _ := connectproto.UnmarshalErrorDetail(d); m != nil && d.Type == waitingDetail {
				return &waitedOn{err, decodeDependents(m.(*pb.CancelDependents))}
			}
		}
	}
	return err
}

// ReadDetail has the kit read this schema's ErrorDetail as its own, which
// has the same fields: see Refuse.
func ReadDetail(next connect.ClientFunc) connect.ClientFunc {
	return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
		s, err := next(ctx, spec)
		if err != nil {
			return nil, err
		}
		return &detailStream{s}, nil
	}
}

type detailStream struct{ connect.ClientStream }

// Receive is where a server's error arrives, whatever the call.
func (s *detailStream) Receive(m any) error {
	err := s.ClientStream.Receive(m)
	ce := (*connect.Error)(nil)
	if !errors.As(err, &ce) {
		return err
	}
	for _, d := range ce.Details() {
		if d.Type == ownDetail {
			// Alone: the server sends the kit's too, without the code.
			told := connect.NewError(ce.Code(), ce.Message()).WithRemote().WithDetail(&connect.ErrorDetail{Type: kitDetail, Value: d.Value})
			for _, more := range ce.Details() {
				if more.Type == waitingDetail {
					told = told.WithDetail(more)
				}
			}
			return told
		}
	}
	return err
}
