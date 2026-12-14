package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/lowaa/slop-factory/slop-bot/internal/shellwords"
	"github.com/lowaa/slop-factory/slop-bot/internal/sqlitex"
)

// Snapshot is one database's copy, taken before the new build can migrate
// it: the old binary refuses a schema newer than its own, so a rollback
// needs the database as the old binary left it, not just the binary.
type Snapshot struct {
	DB string
	// Prev is where the copy goes, <DB>.prev; empty when DB doesn't exist
	// yet, so there is nothing to copy.
	Prev string
}

// PlanSnapshots is a snapshot of each of dbs that exists.
func PlanSnapshots(dbs []string) ([]*Snapshot, error) {
	out := make([]*Snapshot, 0, len(dbs))
	for _, db := range dbs {
		s := &Snapshot{DB: db}
		switch _, err := os.Stat(db); {
		case err == nil:
			s.Prev = db + ".prev"
		case !errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("upgrade: %w", err)
		}
		out = append(out, s)
	}
	return out, nil
}

// TakeSnapshots copies each planned database to its Prev. Every copy is
// taken before any replaces its Prev: the Prevs are a set, the binary's
// among them, and a failure part way must leave the last upgrade's set
// whole, for the rollback it printed.
func TakeSnapshots(ctx context.Context, snaps []*Snapshot) error {
	var staged []*Snapshot
	defer func() {
		for _, s := range staged {
			_ = os.Remove(s.staged())
		}
	}()
	for _, s := range snaps {
		if s.Prev == "" {
			continue
		}
		if err := sqlitex.Snapshot(ctx, s.DB, s.staged()); err != nil {
			return fmt.Errorf("upgrade: keeping a copy of the database to roll back to: %w", err)
		}
		staged = append(staged, s)
	}
	for _, s := range staged {
		if err := os.Rename(s.staged(), s.Prev); err != nil {
			return fmt.Errorf("upgrade: keeping a copy of the database to roll back to: %w", err)
		}
	}
	return nil
}

// staged is where the copy is taken, beside Prev so it renames into place.
func (s *Snapshot) staged() string { return s.Prev + ".new" }

// RolledBackSuffix names where a rollback keeps the database it replaces:
// what was written between the upgrade and the rollback is in it, not in
// the snapshot restored.
const RolledBackSuffix = ".rolled-back"

// Rollback is how to undo an upgrade: the old binary back, and each
// database back to its snapshot.
type Rollback struct {
	Binary *Replaced
	DBs    []*Snapshot
	// Service is whether the installed service runs the binary: the
	// rollback stops it, so no daemon has a database open while it is
	// swapped, and starts it again on the old binary.
	Service bool
}

// Steps are the shell commands that roll back, to run in order, each only
// if the last succeeded. Plain mv and rm, and the old binary where they
// need slop-bot at all: the new one may be why it is rolled back. The
// service is stopped before anything moves, so a stop that fails leaves
// the command to run again.
func (r *Rollback) Steps() []string {
	var steps []string
	if r.Service {
		steps = append(steps, shellwords.Join([]string{r.Binary.Prev})+" service stop")
	}
	steps = append(steps, shellwords.Join([]string{"mv", "-f", r.Binary.Prev, r.Binary.Target}))
	for _, s := range r.DBs {
		steps = append(steps, dbSteps(s)...)
	}
	if r.Service {
		steps = append(steps, shellwords.Join([]string{r.Binary.Target})+" service start")
	}
	return steps
}

// dbSteps move the database aside, WAL and all, then restore its
// snapshot. The WAL goes with the file it belongs to: SQLite replays
// whatever WAL sits beside a database, so a newer one left beside the
// restored file would write the newer schema back into it, and a stale one
// beside the file moved aside would corrupt that. The shared-memory index
// is rebuilt from the WAL, so it is removed rather than kept.
func dbSteps(s *Snapshot) []string {
	db, aside := s.DB, s.DB+RolledBackSuffix
	steps := []string{
		shellwords.Join([]string{"rm", "-f", aside + "-wal", aside + "-shm", db + "-shm"}),
		ifExists(db, "mv", "-f", db, aside),
		ifExists(db+"-wal", "mv", "-f", db+"-wal", aside+"-wal"),
	}
	if s.Prev != "" {
		steps = append(steps, shellwords.Join([]string{"mv", "-f", s.Prev, db}))
	}
	return steps
}

func ifExists(path string, cmd ...string) string {
	return "{ [ ! -e " + shellwords.Join([]string{path}) + " ] || " + shellwords.Join(cmd) + "; }"
}
