package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// handOver is the lease and token work of handing an agent's conversation
// to a person and back: taking the attach lease, rotating the agent's
// token for the TUI (and for any resume, since state.db keeps only hashes),
// and letting the lease go. Each method is one write, with nothing of the
// agent's state in it: the caller decides when, and what the outcome moves.
type handOver struct {
	leases      leaseStore
	credentials Credentials
	// leaseFor is how long a lease taken or renewed now lasts.
	leaseFor func() time.Duration
	clock    clock.Clock
	logger   *slog.Logger
}

// leaseStore is where attach leases and token hashes are kept
// (state.Agents).
type leaseStore interface {
	AcquireLease(ctx context.Context, id ident.AgentID, l *state.Lease) error
	RenewLease(ctx context.Context, id ident.AgentID, l *state.Lease) error
	ReleaseLease(ctx context.Context, id ident.AgentID, holder string) error
	ReleaseExpiredLease(ctx context.Context, id ident.AgentID, holder string, at time.Time) error
	RotateTokenHash(ctx context.Context, id ident.AgentID, hash string) error
}

func (m *Manager) newHandOver(leases leaseStore) *handOver {
	return &handOver{
		leases: leases, credentials: m.opts.Credentials,
		leaseFor: func() time.Duration { return m.opts.Config.Agents.AttachLease.D() },
		clock:    m.opts.Clock, logger: m.opts.Logger,
	}
}

func (h *handOver) lease(holder string) *state.Lease {
	return &state.Lease{Holder: holder, ExpiresAt: h.clock.Now().Add(h.leaseFor())}
}

// take takes holder's lease on the agent: the first half of a hand-over.
// One already held is a *state.LeaseHeldError.
func (h *handOver) take(ctx context.Context, id ident.AgentID, holder string) error {
	return h.leases.AcquireLease(ctx, id, h.lease(holder))
}

// renew renews holder's lease; one holder no longer has is ErrNotAttached.
func (h *handOver) renew(ctx context.Context, id ident.AgentID, holder string) error {
	if err := h.leases.RenewLease(ctx, id, h.lease(holder)); err != nil {
		return asNotAttached(err)
	}
	return nil
}

// rotate gives the agent a new token, retiring the old one: the second half
// of a hand-over, and part of every resume.
func (h *handOver) rotate(ctx context.Context, id ident.AgentID) (string, error) {
	token, hash, err := h.credentials.Issue()
	if err != nil {
		return "", err
	}
	if err := h.leases.RotateTokenHash(ctx, id, hash); err != nil {
		return "", err
	}
	return token, nil
}

// release lets go of holder's lease where failing to is only worth a log:
// it would expire anyway. One already released is fine.
func (h *handOver) release(ctx context.Context, id ident.AgentID, holder string) {
	if err := h.releaseOwn(ctx, id, holder); err != nil {
		h.logger.Warn("agents: releasing an attach lease", "agent", id, "err", err)
	}
}

// releaseOwn is release, giving back a failure: a lease that isn't
// holder's (ErrConflict) is let go of already.
func (h *handOver) releaseOwn(ctx context.Context, id ident.AgentID, holder string) error {
	if err := h.leases.ReleaseLease(ctx, id, holder); err != nil && !errors.Is(err, state.ErrConflict) {
		return err
	}
	return nil
}

// releaseHeld lets go of holder's lease for a hand-back, which must hold it:
// one it doesn't is ErrNotAttached.
func (h *handOver) releaseHeld(ctx context.Context, id ident.AgentID, holder string) error {
	if err := h.leases.ReleaseLease(ctx, id, holder); err != nil {
		return asNotAttached(err)
	}
	return nil
}

// releaseExpired lets go of holder's lease if it had expired at at: a
// heartbeat or reconnect since has renewed it, and wins.
func (h *handOver) releaseExpired(ctx context.Context, id ident.AgentID, holder string, at time.Time) error {
	return h.leases.ReleaseExpiredLease(ctx, id, holder, at)
}

// asNotAttached is err, as ErrNotAttached when it says the lease isn't the
// caller's.
func asNotAttached(err error) error {
	if errors.Is(err, state.ErrConflict) {
		return fmt.Errorf("%w: %w", ErrNotAttached, err)
	}
	return err
}
