package local_test

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestOpenFailsWithoutTheStoresID(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tickets.db")
	opts := &local.Options{Path: path, Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(0, 0))}
	s, err := local.Open(t.Context(), opts)
	require.NoError(t, err)
	require.NoError(t, sqlitextest.Exec(t, s.DB(), `DELETE FROM store`))
	require.NoError(t, s.Close())
	_, err = local.Open(t.Context(), opts)
	assert.ErrorContains(t, err, "local: reading the store's id")
}

// The server answers WhoAmI with StoreID, and must agree with what local
// mode's daemon gets from StoreOf.
func TestStoreIDIsWhatStoreOfSays(t *testing.T) {
	t.Parallel()
	s := newBackend(t, &tickets.Config{}).open(t)
	of, err := s.StoreOf(t.Context(), "1")
	require.NoError(t, err)
	assert.Equal(t, of, s.StoreID())
	require.NoError(t, ident.CheckStoreID(of))
}
