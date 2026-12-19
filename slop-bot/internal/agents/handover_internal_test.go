package agents

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// These test the hand-over's lease and token writes at their own seam,
// against a real state.db: what a hand-over, a hand-back and the expiry
// sweep each get from it.

func handingOver(t *testing.T) (*handOver, *agent) {
	t.Helper()
	a := storedAgent(t)
	a.mgr().cfg().Agents.AttachLease = config.Duration(time.Minute)
	return a.mgr().handOver, a
}

func leaseOf(t *testing.T, a *agent) *state.Lease {
	t.Helper()
	rec, err := a.mgr().opts.State.Agents.Get(context.Background(), a.id)
	require.NoError(t, err)
	return rec.Lease
}

// A lease is taken for attach_lease from now, and only by one holder at a
// time; renewing it moves its expiry on, and only its holder may.
func TestALeaseIsOneHoldersForAttachLease(t *testing.T) {
	t.Parallel()
	h, a := handingOver(t)
	ctx := context.Background()
	fake := h.clock.(*clock.Fake)

	require.NoError(t, h.take(ctx, a.id, "cli-1"))
	assert.Equal(t, &state.Lease{Holder: "cli-1", ExpiresAt: fake.Now().Add(time.Minute)}, leaseOf(t, a))
	var held *state.LeaseHeldError
	require.ErrorAs(t, h.take(ctx, a.id, "cli-2"), &held)
	assert.Equal(t, "cli-1", held.Holder)

	fake.Advance(30 * time.Second)
	require.NoError(t, h.renew(ctx, a.id, "cli-1"))
	assert.Equal(t, fake.Now().Add(time.Minute), leaseOf(t, a).ExpiresAt)
	assert.ErrorIs(t, h.renew(ctx, a.id, "cli-2"), ErrNotAttached)
}

// A hand-back must hold the lease it lets go of, so one already handed back
// (by the sweep, say) is told it isn't attached; the lenient release, for
// a lease that would expire anyway, takes one already gone quietly.
func TestAHandBackMustHoldTheLeaseItReleases(t *testing.T) {
	t.Parallel()
	h, a := handingOver(t)
	var logs bytes.Buffer
	h.logger = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	require.NoError(t, h.take(ctx, a.id, "cli-1"))

	assert.ErrorIs(t, h.releaseHeld(ctx, a.id, "cli-2"), ErrNotAttached)
	require.NoError(t, h.releaseHeld(ctx, a.id, "cli-1"))
	assert.Nil(t, leaseOf(t, a))
	assert.ErrorIs(t, h.releaseHeld(ctx, a.id, "cli-1"), ErrNotAttached, "already handed back")

	h.release(ctx, a.id, "cli-1")
	assert.Empty(t, logs.String(), "a lease already gone is no failure")
}

// The sweep's release is only of a lease still expired when it writes: a
// heartbeat that renewed it meanwhile wins.
func TestTheSweepReleasesOnlyAnExpiredLease(t *testing.T) {
	t.Parallel()
	h, a := handingOver(t)
	ctx := context.Background()
	fake := h.clock.(*clock.Fake)
	require.NoError(t, h.take(ctx, a.id, "cli-1"))

	assert.ErrorIs(t, h.releaseExpired(ctx, a.id, "cli-1", fake.Now()), state.ErrConflict, "not expired yet")
	require.NoError(t, h.releaseExpired(ctx, a.id, "cli-1", fake.Now().Add(time.Minute)))
	assert.Nil(t, leaseOf(t, a))
}

// A rotated token is the one the socket's auth now knows the agent by, and
// the old one is retired; one that couldn't be issued changes nothing.
func TestARotatedTokenRetiresTheOldOne(t *testing.T) {
	t.Parallel()
	h, a := handingOver(t)
	ctx := context.Background()
	agents := a.mgr().opts.State.Agents

	token, err := h.rotate(ctx, a.id)
	require.NoError(t, err)

	p, err := agents.AgentForTokenHash(ctx, control.HashToken(token))
	require.NoError(t, err)
	assert.Equal(t, a.id, p.Agent)
	_, err = agents.AgentForTokenHash(ctx, control.HashToken("token"))
	require.Error(t, err, "storedAgent's token is retired")

	h.credentials = failingCredentials{}
	_, err = h.rotate(ctx, a.id)
	require.ErrorIs(t, err, errNoTokens)
	_, err = agents.AgentForTokenHash(ctx, control.HashToken(token))
	assert.NoError(t, err, "still the agent's")
}

func TestCancelledHandoverPreservesTheLeaseAndCredentials(t *testing.T) {
	t.Parallel()
	h, a := handingOver(t)
	var logs bytes.Buffer
	h.logger = slog.New(slog.NewTextHandler(&logs, nil))
	const holder = "private-holder"
	require.NoError(t, h.take(t.Context(), a.id, holder))
	before := leaseOf(t, a)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	token, err := h.rotate(ctx, a.id)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, token)
	require.ErrorIs(t, h.renew(ctx, a.id, holder), context.Canceled)
	h.release(ctx, a.id, holder)
	assert.Contains(t, logs.String(), "releasing an attach lease")
	assert.NotContains(t, logs.String(), holder)
	assert.Equal(t, before, leaseOf(t, a))
	principal, err := a.mgr().opts.State.Agents.AgentForTokenHash(t.Context(), control.HashToken("token"))
	require.NoError(t, err)
	assert.Equal(t, a.id, principal.Agent)
}

func TestHandBackCannotClaimAResumeDuringShutdown(t *testing.T) {
	t.Parallel()
	a := storedAgent(t)
	m := a.mgr()
	_, done, err := m.claimStart(t.Context(), a.ticket, a.pool)
	require.NoError(t, err)
	defer done()

	// Shutdown can start while a hand-back is waiting for the original
	// spawn to settle, or before it even asks for the ticket's place.
	m.startBusy = func(ident.TicketID) { m.cancelBase() }
	_, _, err = m.claimStart(t.Context(), a.ticket, a.pool)
	require.ErrorIs(t, err, ErrStopping)
	require.True(t, m.slots.beginDrain())
	_, _, err = m.claimStart(t.Context(), a.ticket, a.pool)
	require.ErrorIs(t, err, ErrStopping)
}

var errNoTokens = errors.New("no tokens today")

type failingCredentials struct{}

func (failingCredentials) Issue() (string, string, error) { return "", "", errNoTokens }
