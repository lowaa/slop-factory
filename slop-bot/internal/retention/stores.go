package retention

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

type stores struct {
	tickets, state, chats, media sqlitex.Q
	active                       []string
	// shared tickets are on a server, whose they are to delete: tickets is
	// then nil.
	shared bool
}

// State commits first, including the journal. Release the media writer
// last so no bytes can be collected ahead of their referencing messages.
func access(ctx context.Context, paths *paths.Paths, cfg *config.Config, write bool, fn func(*stores) error) error {
	tickets := paths.TicketsDB()
	if cfg.Ticketing.System == config.TicketingGitHub {
		tickets = paths.GitHubDB()
	}
	db := &stores{shared: cfg.Ticketing.Shared()}
	files := []struct {
		name, path string
		dest       *sqlitex.Q
	}{
		{"media", paths.ArtifactsDB(), &db.media},
		{"tickets", tickets, &db.tickets},
		{"conversations", paths.ConversationsDB(), &db.chats},
		{"state", paths.StateDB(), &db.state},
	}
	var open func(int) error
	open = func(i int) error {
		if i == len(files) {
			return fn(db)
		}
		f := files[i]
		if f.dest == &db.tickets && db.shared {
			return open(i + 1)
		}
		if !write && (f.dest == &db.media || f.dest == &db.chats) {
			if _, err := os.Stat(f.path); errors.Is(err, os.ErrNotExist) {
				return open(i + 1)
			}
		}
		run := sqlitex.ReadFile
		if write {
			run = sqlitex.WriteFile
		}
		var entered bool
		err := run(ctx, f.path, func(_ context.Context, q sqlitex.Q) error {
			entered = true
			*f.dest = q
			return open(i + 1)
		})
		if err != nil && !entered {
			return fmt.Errorf("retention: reading %s: %w", f.name, err)
		}
		return err
	}
	return open(0)
}

func (db *stores) plan(ctx context.Context, cfg *config.Config, now time.Time, scope Scope, enforceFeed bool) (*planner, error) {
	p := &planner{
		preview: Preview{At: now.UTC(), Unresolved: map[string]int64{}},
		groups:  map[string]*Group{}, refs: map[string][]string{}, keep: cfg.Retention.Linked(),
		files: map[string][]string{}, chatOwners: map[int64]string{}, scope: scope, enforceFeed: enforceFeed,
	}
	if enforceFeed {
		if err := db.state.NewRaw("SELECT coalesce(max(cast(position AS INTEGER)),0) FROM cursors WHERE system='local'").Scan(ctx, &p.handled); err != nil {
			return nil, err
		}
	}
	p.shared = db.shared
	if db.shared {
		// Every ticket is held, and so is all that is linked to one.
	} else if err := p.tickets(ctx, db.tickets); err != nil {
		return nil, fmt.Errorf("retention: reading tickets: %w", err)
	}
	if err := p.state(ctx, db.state, cfg.Retention.Events.D()); err != nil {
		return nil, fmt.Errorf("retention: reading state: %w", err)
	}
	for _, id := range db.active {
		p.group(id).protect("worker still running")
	}
	if db.chats != nil {
		if err := p.conversations(ctx, db.chats, cfg.Retention.Default.D()); err != nil {
			return nil, fmt.Errorf("retention: reading conversations: %w", err)
		}
	}
	if db.media != nil {
		if err := p.media(ctx, db, cfg.Retention.Default.D()); err != nil {
			return nil, fmt.Errorf("retention: reading media: %w", err)
		}
	}
	p.finish()
	return p, nil
}
