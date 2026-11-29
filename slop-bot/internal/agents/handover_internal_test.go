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
)

// These test the hand-over's lease and token writes at their own seam,
// against a real state.db: what a hand-over, a hand-back and the expiry
// sweep each get from it.

func handingOver(t *testing.T) (*handOver, *runner) {
	t.Helper()
	r := storedRunner(t)
	r.m.opts.Config.Agents.AttachLease = config.Duration(time.Minute)
	return r.m.handOver, r
}

func leaseOf(t *testing.T, r *runner) *state.Lease {
	t.Helper()
	a, err := r.m.opts.State.Agents.Get(context.Background(), r.id)
	require.NoError(t, err)
	return a.Lease
}

// A lease is taken for attach_lease from now, and only by one holder at a
// time; renewing it moves its expiry on, and only its holder may.
func TestALeaseIsOneHoldersForAttachLease(t *testing.T) {
	t.Parallel()
	h, r := handingOver(t)
	ctx := context.Background()
	fake := h.clock.(*clock.Fake)

	require.NoError(t, h.take(ctx, r.id, "cli-1"))
	assert.Equal(t, &state.Lease{Holder: "cli-1", ExpiresAt: fake.Now().Add(time.Minute)}, leaseOf(t, r))
	var held *state.LeaseHeldError
	require.ErrorAs(t, h.take(ctx, r.id, "cli-2"), &held)
	assert.Equal(t, "cli-1", held.Holder)

	fake.Advance(30 * time.Second)
	require.NoError(t, h.renew(ctx, r.id, "cli-1"))
	assert.Equal(t, fake.Now().Add(time.Minute), leaseOf(t, r).ExpiresAt)
	assert.ErrorIs(t, h.renew(ctx, r.id, "cli-2"), ErrNotAttached)
}

// A hand-back must hold the lease it lets go of, so one already handed back
// (by the sweep, say) is told it isn't attached; the lenient release, for
// a lease that would expire anyway, takes one already gone quietly.
func TestAHandBackMustHoldTheLeaseItReleases(t *testing.T) {
	t.Parallel()
	h, r := handingOver(t)
	var logs bytes.Buffer
	h.logger = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	require.NoError(t, h.take(ctx, r.id, "cli-1"))

	assert.ErrorIs(t, h.releaseHeld(ctx, r.id, "cli-2"), ErrNotAttached)
	require.NoError(t, h.releaseHeld(ctx, r.id, "cli-1"))
	assert.Nil(t, leaseOf(t, r))
	assert.ErrorIs(t, h.releaseHeld(ctx, r.id, "cli-1"), ErrNotAttached, "already handed back")

	h.release(ctx, r.id, "cli-1")
	assert.Empty(t, logs.String(), "a lease already gone is no failure")
}

// The sweep's release is only of a lease still expired when it writes: a
// heartbeat that renewed it meanwhile wins.
func TestTheSweepReleasesOnlyAnExpiredLease(t *testing.T) {
	t.Parallel()
	h, r := handingOver(t)
	ctx := context.Background()
	fake := h.clock.(*clock.Fake)
	require.NoError(t, h.take(ctx, r.id, "cli-1"))

	assert.ErrorIs(t, h.releaseExpired(ctx, r.id, "cli-1", fake.Now()), state.ErrConflict, "not expired yet")
	require.NoError(t, h.releaseExpired(ctx, r.id, "cli-1", fake.Now().Add(time.Minute)))
	assert.Nil(t, leaseOf(t, r))
}

// A rotated token is the one the socket's auth now knows the agent by, and
// the old one is retired; one that couldn't be issued changes nothing.
func TestARotatedTokenRetiresTheOldOne(t *testing.T) {
	t.Parallel()
	h, r := handingOver(t)
	ctx := context.Background()
	agents := r.m.opts.State.Agents

	token, err := h.rotate(ctx, r.id)
	require.NoError(t, err)

	p, err := agents.AgentForTokenHash(ctx, control.HashToken(token))
	require.NoError(t, err)
	assert.Equal(t, r.id, p.Agent)
	_, err = agents.AgentForTokenHash(ctx, control.HashToken("token"))
	require.Error(t, err, "storedRunner's token is retired")

	h.credentials = failingCredentials{}
	_, err = h.rotate(ctx, r.id)
	require.ErrorIs(t, err, errNoTokens)
	_, err = agents.AgentForTokenHash(ctx, control.HashToken(token))
	assert.NoError(t, err, "still the agent's")
}

var errNoTokens = errors.New("no tokens today")

type failingCredentials struct{}

func (failingCredentials) Issue() (string, string, error) { return "", "", errNoTokens }
