package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

// retiredIn is the retired tickets that the database at path has, each with
// its store, and the ones that apply now.
func retiredIn(t *testing.T, path string) (all, applying []string) {
	t.Helper()
	require.NoError(t, sqlitex.ReadFile(t.Context(), path, func(ctx context.Context, q sqlitex.Q) error {
		if err := q.NewRaw("SELECT store || ' ' || id FROM retired_store_tickets ORDER BY 1").Scan(ctx, &all); err != nil {
			return err
		}
		return q.NewRaw("SELECT id FROM retired_tickets ORDER BY 1").Scan(ctx, &applying)
	}))
	return all, applying
}

func retireDatabases(p *paths.Paths) []string {
	return []string{p.StateDB(), p.ConversationsDB(), p.ArtifactsDB()}
}

// A host purges ticket 3, is stopped before the purge has reached every
// database, and joins a ticket server that is away: the purge is finished as
// one of its own ticket 3, and the server's ticket 3 is free everywhere.
func TestJoiningATicketServerLeavesItsTicketsUnretired(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	log := slog.New(slog.DiscardHandler)
	chats, err := conversation.Open(t.Context(), p, clock.Real{}, log)
	require.NoError(t, err)
	require.NoError(t, chats.Close())
	media, err := artifact.Open(t.Context(), &artifact.Options{Paths: p, Logger: log, Clock: clock.Real{}})
	require.NoError(t, err)
	require.NoError(t, media.Close())

	d := newDaemon(t, p)
	require.NoError(t, run(t, d, p)())
	own := d.backend.Store
	require.Regexp(t, "^s", own)
	pending := fmt.Sprintf(`{"Data":%q,"Tickets":[{"ID":"3","Version":1,"Last":0}]}`, p.Data.Path)
	require.NoError(t, sqlitex.WriteFile(t.Context(), p.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
		if _, err := q.NewRaw("INSERT INTO retired_store_tickets (store, id) VALUES (?, '3')", own).Exec(ctx); err != nil {
			return err
		}
		_, err := q.NewRaw("INSERT INTO settings (key, value, updated_at) VALUES ('retention.pending', ?, 0)", pending).Exec(ctx)
		return err
	}))

	token := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(token, []byte("token"), 0o600))
	joined := newDaemonWithConfig(t, p, fmt.Appendf(nil,
		"host: {name: den}\nticketing: {system: slop-tickets, url: 'http://127.0.0.1:1', token_file: %q}\n", token))
	stop := run(t, joined, p)
	for _, path := range retireDatabases(p) {
		all, applying := retiredIn(t, path)
		assert.Equal(t, []string{own + " 3"}, all, path)
		assert.Empty(t, applying, path)
	}
	require.NoError(t, stop())

	run(t, newDaemon(t, p), p)
	for _, path := range retireDatabases(p) {
		_, applying := retiredIn(t, path)
		assert.Equal(t, []string{"3"}, applying, "%s, back on its own tickets", path)
	}
}
