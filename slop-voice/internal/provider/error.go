package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-voice/internal/child"
	"github.com/lowaa/slop-factory/slop-voice/internal/config"
	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Reason says why a provider can't work. It is a fixed set, so it is safe
// to log, to show and to use as a metric label.
type Reason string

const (
	ReasonUnreachable  Reason = "unreachable"
	ReasonTimeout      Reason = "timeout"
	ReasonUnauthorised Reason = "unauthorised"
	// ReasonRejected is any other refusal by the provider.
	ReasonRejected Reason = "rejected"
	// ReasonBadResponse is an answer that isn't what the adapter's API says.
	ReasonBadResponse Reason = "bad_response"
	// ReasonModelNotFound is an endpoint without the configured model.
	ReasonModelNotFound Reason = "model_not_found"
	// ReasonModelNotInstalled is a local model whose files aren't here.
	ReasonModelNotInstalled Reason = "model_not_installed"
	// ReasonModelDamaged is one whose files aren't what was installed.
	ReasonModelDamaged Reason = "model_damaged"
	// ReasonDeviceUnavailable is a local model whose device isn't there. It
	// is never run on another one instead.
	ReasonDeviceUnavailable Reason = "device_unavailable"
	// ReasonEngineNotInstalled is a local model whose engine isn't here.
	ReasonEngineNotInstalled Reason = "engine_not_installed"
	// ReasonEngineFailed is an engine that crashed, or couldn't do it.
	ReasonEngineFailed          Reason = "engine_failed"
	ReasonCredentialUnavailable Reason = "credential_unavailable" // #nosec G101 -- a reason, not a credential
	// ReasonDestinationRefused is a local endpoint that led elsewhere.
	ReasonDestinationRefused Reason = "destination_refused"
	// ReasonHarnessUnavailable is a summariser whose harness isn't installed
	// or doesn't start.
	ReasonHarnessUnavailable Reason = "harness_unavailable"
	// ReasonNotToolFree is a harness that can't be held to text alone.
	ReasonNotToolFree Reason = "not_tool_free"
	// ReasonUnconfigured is a kind that no profile is selected for.
	ReasonUnconfigured Reason = "unconfigured"
	ReasonInternal     Reason = "internal"
)

// Reasons is every one of them.
func Reasons() []Reason {
	return []Reason{
		ReasonUnreachable, ReasonTimeout, ReasonUnauthorised, ReasonRejected,
		ReasonBadResponse, ReasonModelNotFound, ReasonModelNotInstalled, ReasonModelDamaged,
		ReasonDeviceUnavailable, ReasonEngineNotInstalled, ReasonEngineFailed, ReasonCredentialUnavailable,
		ReasonDestinationRefused, ReasonHarnessUnavailable, ReasonNotToolFree, ReasonUnconfigured,
		ReasonInternal,
	}
}

// Error is a provider's failure. It has no cause to unwrap: a provider's
// own words can quote the audio's transcript or the text to speak.
type Error struct {
	Kind    config.Kind
	Profile string
	Reason  Reason
	// Status is the HTTP status of an endpoint's refusal, or 0.
	Status int
}

// NewError is p failing for reason.
func NewError(p *config.Profile, reason Reason) *Error {
	return &Error{Kind: p.Kind, Profile: p.Name, Reason: reason}
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s provider %s: %s", e.Kind, e.Profile, e.Reason)
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	return s
}

// Contain is err in a form that is safe to log: an *Error, a
// cancellation or a discard as it is, and anything else as p's reason alone.
func Contain(p *config.Profile, err error) error {
	var known *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &known):
		return known
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, content.ErrDiscarded):
		return content.ErrDiscarded
	case errors.Is(err, context.DeadlineExceeded):
		return NewError(p, ReasonTimeout)
	}
	return NewError(p, ReasonInternal)
}

// EngineFailure is a local engine's error as p's.
func EngineFailure(p *config.Profile, err error) error {
	var known *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &known), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, content.ErrDiscarded):
		return Contain(p, err)
	case errors.Is(err, child.ErrNotInstalled):
		return NewError(p, ReasonEngineNotInstalled)
	}
	return NewError(p, ReasonEngineFailed)
}

// ReasonOf is err's reason, for one that Contain has passed.
func ReasonOf(err error) Reason {
	var known *Error
	if errors.As(err, &known) {
		return known.Reason
	}
	return ReasonInternal
}
