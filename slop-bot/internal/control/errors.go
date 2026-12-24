package control

import (
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect/v2"
)

// The control layer's own refusals, which every registry has.
var (
	// ErrBadRequest is a request body or query the daemon can't read.
	ErrBadRequest = errors.New("bad request")
	// ErrUserOnlyRoute is an agent calling a route that is the user's.
	ErrUserOnlyRoute = errors.New("only the user may call this")
	// ErrAgentOnlyRoute is the user calling a route that acts on the
	// calling agent.
	ErrAgentOnlyRoute = errors.New("only an agent may call this, with its token")
	// ErrVersionSkew is the CLI and the daemon running different builds,
	// whose API differs.
	ErrVersionSkew = errors.New("the slop-bot CLI and daemon are different versions")
	// ErrNoRoute is a path the daemon doesn't serve.
	ErrNoRoute = errors.New("the daemon has no such route")
	// ErrInternal is any error the registry doesn't know: its detail stays
	// in the daemon's log, under the request id.
	ErrInternal = errors.New("internal error")
)

// ErrorCode is one refusal the API answers with: its sentinel, the stable
// code clients match it by, and its HTTP status.
type ErrorCode struct {
	Err    error
	Code   string
	Status int
}

// Errors maps sentinels to codes and back: the daemon writes a code for an
// error, and the client turns the code back into the sentinel, so errors.Is
// works across the socket. Order matters: the first entry an error matches
// is its code, so a sentinel wrapping another comes before it.
type Errors struct {
	codes  []ErrorCode
	byCode map[string]*ErrorCode
	quiet  []error
}

// The codes Authenticate answers with, before any route's registry.
var (
	unknownTokenCode = ErrorCode{ErrUnknownToken, "unknown_token", http.StatusUnauthorized}
	lookupFailedCode = ErrorCode{errLookupFailed, "token_lookup_failed", http.StatusServiceUnavailable}
	// versionSkewCode is also the client's own, for a daemon it refuses.
	versionSkewCode = ErrorCode{ErrVersionSkew, "version_skew", http.StatusBadRequest}
)

func builtinCodes() []ErrorCode {
	return []ErrorCode{
		unknownTokenCode,
		lookupFailedCode,
		{ErrUserOnlyRoute, "user_only_route", http.StatusForbidden},
		{ErrAgentOnlyRoute, "agent_only_route", http.StatusForbidden},
		versionSkewCode,
		{ErrBadRequest, "bad_request", http.StatusBadRequest},
		{ErrNoRoute, "no_route", http.StatusNotFound},
		{ErrInternal, "internal", http.StatusInternalServerError},
	}
}

// NewErrors is a registry of codes after the control layer's own. A code
// given twice, or blank, is a programming error.
func NewErrors(codes ...ErrorCode) *Errors {
	e := &Errors{byCode: map[string]*ErrorCode{}}
	// The control layer's own go after the domain's, internal last: a
	// domain error wrapping ErrBadRequest keeps its own code.
	e.codes = append(append([]ErrorCode(nil), codes...), builtinCodes()...)
	for i := range e.codes {
		c := &e.codes[i]
		if c.Code == "" || c.Err == nil || c.Status == 0 {
			panic(fmt.Sprintf("control: incomplete error code %+v", *c))
		}
		if _, dup := e.byCode[c.Code]; dup {
			panic("control: error code " + c.Code + " given twice")
		}
		e.byCode[c.Code] = c
	}
	return e
}

// Quiet names causes whose refusals are expected waits: they are logged at
// debug, not info. Genuine errors are not affected.
func (e *Errors) Quiet(causes ...error) *Errors {
	e.quiet = append(e.quiet, causes...)
	return e
}

// IsQuiet reports whether err is one of the registry's quiet causes.
func (e *Errors) IsQuiet(err error) bool {
	for _, cause := range e.quiet {
		if errors.Is(err, cause) {
			return true
		}
	}
	return false
}

// For is err's code; an error the registry doesn't know is internal.
func (e *Errors) For(err error) *ErrorCode {
	for i := range e.codes {
		if errors.Is(err, e.codes[i].Err) {
			return &e.codes[i]
		}
	}
	return e.byCode["internal"]
}

// Sentinel is the error a code stands for, or nil for a code this build
// doesn't know (a newer daemon's).
func (e *Errors) Sentinel(code string) error {
	if c, ok := e.byCode[code]; ok {
		return c.Err
	}
	return nil
}

// connectCodes are the Connect codes of the registry's statuses.
var connectCodes = map[int]connect.Code{
	http.StatusBadRequest:            connect.CodeInvalidArgument,
	http.StatusUnauthorized:          connect.CodeUnauthenticated,
	http.StatusForbidden:             connect.CodePermissionDenied,
	http.StatusNotFound:              connect.CodeNotFound,
	http.StatusConflict:              connect.CodeFailedPrecondition,
	http.StatusGone:                  connect.CodeOutOfRange,
	http.StatusRequestEntityTooLarge: connect.CodeResourceExhausted,
	http.StatusTooManyRequests:       connect.CodeResourceExhausted,
	http.StatusInternalServerError:   connect.CodeInternal,
	http.StatusNotImplemented:        connect.CodeUnimplemented,
	http.StatusServiceUnavailable:    connect.CodeUnavailable,
}

func connectCode(ec *ErrorCode) connect.Code {
	if ec.Err == ErrNoRoute {
		// What Connect itself answers for a method a server doesn't have.
		return connect.CodeUnimplemented
	}
	if c, ok := connectCodes[ec.Status]; ok {
		return c
	}
	return connect.CodeUnknown
}

// status is an answer's HTTP status: its registry entry's, or for a code this
// build doesn't know, the nearest to the Connect code it came with.
func (e *Errors) status(code string, c connect.Code) int {
	if ec, ok := e.byCode[code]; ok {
		return ec.Status
	}
	switch c {
	case connect.CodeInvalidArgument:
		return http.StatusBadRequest
	case connect.CodeUnauthenticated:
		return http.StatusUnauthorized
	case connect.CodePermissionDenied:
		return http.StatusForbidden
	case connect.CodeNotFound:
		return http.StatusNotFound
	case connect.CodeUnimplemented:
		return http.StatusNotImplemented
	case connect.CodeUnavailable:
		return http.StatusServiceUnavailable
	case connect.CodeInternal, connect.CodeUnknown, connect.CodeDataLoss, connect.CodeDeadlineExceeded:
		return http.StatusInternalServerError
	}
	// A refusal of some kind: never retried, as a 5xx would be.
	return http.StatusConflict
}
