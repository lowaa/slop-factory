package state_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnUnansweredTicketWriteKeepsItsName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	first, earlier, err := f.Writes.Begin(ctx, "comment")
	require.NoError(t, err)
	assert.False(t, earlier)
	again, earlier, err := f.Writes.Begin(ctx, "comment")
	require.NoError(t, err)
	assert.True(t, earlier)
	assert.Equal(t, first, again)
	other, earlier, err := f.Writes.Begin(ctx, "another comment")
	require.NoError(t, err)
	assert.False(t, earlier)
	assert.NotEqual(t, first, other)

	require.NoError(t, f.Writes.End(ctx, first))
	fresh, earlier, err := f.Writes.Begin(ctx, "comment")
	require.NoError(t, err)
	assert.False(t, earlier, "it was answered: this is a new one")
	assert.NotEqual(t, first, fresh)

	f.clock.Advance(23 * time.Hour)
	again, earlier, err = f.Writes.Begin(ctx, "another comment")
	require.NoError(t, err)
	assert.True(t, earlier, "the answer may still be missing within the day")
	assert.Equal(t, other, again)
	f.clock.Advance(time.Hour + time.Second)
	_, earlier, err = f.Writes.Begin(ctx, "another comment")
	require.NoError(t, err)
	assert.False(t, earlier, "after a day it is somebody saying it again")
}

func TestTicketWriteStorageFailures(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, f.exec(t, "DROP TABLE ticket_writes"))
	_, _, err := f.Writes.Begin(t.Context(), "comment")
	require.ErrorContains(t, err, "naming a ticket write")
	require.ErrorContains(t, f.Writes.End(t.Context(), "id"), "ending a ticket write")
}
