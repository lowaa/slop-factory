package feedrun_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/internal/feedrun"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestAFeedRunsOnce(t *testing.T) {
	t.Parallel()
	r := feedrun.New()
	broken := errors.New("no server")
	require.ErrorIs(t, r.Start(func(context.Context) (func(), error) { return nil, broken }), broken)
	release := make(chan struct{})
	run := func(ctx context.Context) (func(), error) {
		return func() {
			<-ctx.Done()
			<-release
		}, nil
	}
	require.NoError(t, r.Start(run), "after one that failed")
	require.ErrorIs(t, r.Start(run), tickets.ErrAlreadyStarted)

	expired, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, r.Stop(expired), context.Canceled, "it hasn't stopped yet")
	close(release)
	require.NoError(t, r.Stop(t.Context()))
	_, open := <-r.Events
	assert.False(t, open)
	require.ErrorIs(t, r.Start(run), tickets.ErrStopped)
}

func TestStoppingAFeedThatNeverStarted(t *testing.T) {
	t.Parallel()
	r := feedrun.New()
	require.NoError(t, r.Stop(t.Context()))
	require.NoError(t, r.Stop(t.Context()))
	_, open := <-r.Events
	assert.False(t, open)
}
