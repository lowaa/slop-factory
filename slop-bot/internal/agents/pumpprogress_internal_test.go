package agents

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// waitAsync starts p.wait, returning its result once it returns.
func waitAsync(p *pumpProgress) <-chan error {
	out := make(chan error, 1)
	go func() { out <- p.wait(context.Background()) }()
	return out
}

func TestCatchingUpWithNothingReadReturnsAtOnce(t *testing.T) {
	t.Parallel()
	var p pumpProgress
	require.NoError(t, p.wait(context.Background()))
	p.done(p.read())
	require.NoError(t, p.wait(context.Background()))
}

// Two pumps overlap as a replaced conversation's gives way to its
// successor's: catching up waits for both, in whatever order they finish.
func TestCatchingUpWaitsForEveryEventReadBeforeIt(t *testing.T) {
	t.Parallel()
	var p pumpProgress
	first, second := p.read(), p.read()
	p.done(second)
	gaveUp, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, p.wait(gaveUp), context.Canceled, "the first is still under way")
	got := waitAsync(&p)
	p.done(first)
	require.NoError(t, <-got)
}

// An event read after the wait began is the caller's to come before, not
// after: the wait doesn't hold out for it.
func TestCatchingUpDoesntWaitForEventsReadAfterIt(t *testing.T) {
	t.Parallel()
	var p pumpProgress
	first := p.read()
	got := waitAsync(&p)
	// Ensure the waiter has taken its mark before the next read: it is
	// waiting once it has made changed.
	for {
		p.mu.Lock()
		armed := p.changed != nil
		p.mu.Unlock()
		if armed {
			break
		}
	}
	later := p.read()
	p.done(first)
	require.NoError(t, <-got)
	p.done(later)
}

func TestCatchingUpEndsWithTheContext(t *testing.T) {
	t.Parallel()
	var p pumpProgress
	n := p.read()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, p.wait(ctx), context.Canceled)
	p.done(n)
}
