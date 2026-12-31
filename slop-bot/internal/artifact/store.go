package artifact

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/go-server-kit/objectstore"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

//go:embed *.sql
var migrations embed.FS

var (
	ErrInvalid = errors.New("artifact: invalid upload")
	ErrQuota   = errors.New("artifact: storage quota exceeded")
	ErrScope   = errors.New("artifact: outside calling worker's scope")
	ErrMissing = errors.New("artifact: revision not found")
)

type Options struct {
	Paths                *paths.Paths
	Agents               *state.Agents
	Logger               *slog.Logger
	Clock                clock.Clock
	MaxBytes, TotalBytes int64
}

type Store struct {
	db      *sqlitex.DB
	objects *objectstore.Local
	opts    Options
}

// Open requires the daemon's exclusive data directory lock. Only a
// previous process can have left reservations behind.
func Open(ctx context.Context, o *Options) (*Store, error) {
	if err := os.MkdirAll(o.Paths.ObjectsDir(), 0o700); err != nil {
		return nil, err
	}
	objects, err := objectstore.NewLocal(o.Paths.ObjectsDir())
	if err != nil {
		return nil, err
	}
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: o.Paths.ArtifactsDB(), Logger: o.Logger, Migrations: migrations, Durable: true})
	if err != nil {
		_ = objects.Close()
		return nil, err
	}
	s := &Store{db: db, objects: objects, opts: *o}
	if err = s.recoverUploads(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *Store) Close() error { return errors.Join(s.db.Close(), s.objects.Close()) }

// UseTicketStore is state.UseTicketStore for artifacts.db.
func (s *Store) UseTicketStore(ctx context.Context, store string) error {
	return state.UseTicketStore(ctx, s.db, store)
}

type Upload struct {
	Title, Repo string
	Size        int64
	Body        io.Reader
}

func (s *Store) publisher(ctx context.Context, by ident.Principal, repo string) (string, error) {
	if !by.Valid() || by.IsUser() {
		return "", ErrScope
	}
	ag, err := s.opts.Agents.Get(ctx, by.Agent)
	if err != nil {
		return "", err
	}
	if ag.EndedAt != nil || ag.Ticket != by.Ticket {
		return "", ErrScope
	}
	if repo == "" && len(ag.Worktrees) == 0 {
		return "", nil
	}
	for _, wt := range ag.Worktrees {
		if (repo == "" && wt.Primary) || repo == wt.Repo {
			return wt.Repo, nil
		}
	}
	return "", ErrScope
}

func (s *Store) Add(ctx context.Context, by ident.Principal, u *Upload) (*Revision, error) {
	repo, err := s.publisher(ctx, by, u.Repo)
	if err != nil {
		return nil, err
	}
	return s.upload(ctx, by, &Revision{Ticket: string(by.Ticket), Agent: string(by.Agent), Repo: repo}, u)
}

func (s *Store) Attach(ctx context.Context, by ident.Principal, u *Upload) (*Revision, error) {
	if !by.Valid() || !by.IsUser() || u.Repo != "" {
		return nil, ErrScope
	}
	return s.upload(ctx, by, &Revision{}, u)
}

// AttachToTicket stores an input that lives as long as ticket does. An agent
// attaches only to its own.
func (s *Store) AttachToTicket(ctx context.Context, by ident.Principal, ticket ident.TicketID, u *Upload) (*Revision, error) {
	if !by.Valid() || ticket == "" || u.Repo != "" {
		return nil, ErrScope
	}
	if !by.IsUser() {
		if ticket != by.Ticket {
			return nil, ErrScope
		}
		if _, err := s.publisher(ctx, by, ""); err != nil {
			return nil, err
		}
	}
	return s.upload(ctx, by, &Revision{Ticket: string(ticket)}, u)
}

// DropTicket deletes what was attached to a deleted ticket. What its agents
// published stays: it is the record of their work.
func (s *Store) DropTicket(ctx context.Context, ticket ident.TicketID) error {
	if ticket == "" {
		return ErrScope
	}
	var dropped []string
	err := s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if err := tx.NewRaw("SELECT id FROM attachments WHERE ticket=?", ticket).Scan(ctx, &dropped); err != nil {
			return err
		}
		// Unpublished first, so a crash before the bytes go leaves what
		// recoverUploads collects.
		if _, err := tx.NewRaw("UPDATE objects SET sha256=NULL WHERE id IN (SELECT id FROM attachments WHERE ticket=?)", ticket).Exec(ctx); err != nil {
			return err
		}
		_, err := tx.NewRaw("DELETE FROM attachments WHERE ticket=?", ticket).Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}
	for _, id := range dropped {
		err = errors.Join(err, s.discard(ctx, id))
	}
	return err
}

func (s *Store) upload(ctx context.Context, by ident.Principal, r *Revision, u *Upload) (*Revision, error) {
	title := strings.TrimSpace(u.Title)
	if title == "" || len(title) > 256 || !utf8.ValidString(title) || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("%w: give a single-line title of 1 to 256 bytes", ErrInvalid)
	}
	if u.Size < 0 || u.Size > s.opts.MaxBytes {
		return nil, fmt.Errorf("%w: size must be between 0 and %d bytes", ErrInvalid, s.opts.MaxBytes)
	}
	r.ID, r.Title, r.Size = uuid.NewString(), title, u.Size
	if err := s.reserve(ctx, r); err != nil {
		return nil, err
	}
	hash := sha256.New()
	err := s.objects.PutIfAbsent(ctx, r.ID, io.TeeReader(u.Body, hash), u.Size)
	if err != nil {
		if errors.Is(err, objectstore.ErrSize) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("%w: body does not match size", ErrInvalid)
		}
		// PutIfAbsent never owns an existing key, even on collision.
		return nil, uploadFailure(err, s.release(context.WithoutCancel(ctx), r.ID))
	}
	r.SHA256 = hex.EncodeToString(hash.Sum(nil))
	if !by.IsUser() {
		_, err = s.publisher(ctx, by, r.Repo)
	}
	if err == nil {
		err = s.publish(ctx, r)
	}
	if err != nil {
		return nil, uploadFailure(err, s.discard(context.WithoutCancel(ctx), r.ID))
	}
	return r, nil
}

// A cleanup failure may contain private filesystem or database details.
// Keep it an internal error even when the upload itself was invalid.
func uploadFailure(cause, cleanup error) error {
	if cleanup != nil {
		return fmt.Errorf("artifact: upload failed (%v), cleanup: %w", cause, cleanup)
	}
	return cause
}

func (s *Store) reserve(ctx context.Context, r *Revision) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		var used, count int64
		if err := tx.NewRaw("SELECT coalesce(sum(size),0), count(*) FROM objects").Scan(ctx, &used, &count); err != nil {
			return err
		}
		// Bound metadata as well, including zero-byte uploads.
		if count >= 100_000 || r.Size > s.opts.TotalBytes-used {
			return ErrQuota
		}
		_, err := tx.NewRaw("INSERT INTO objects (id,size) VALUES (?,?)", r.ID, r.Size).Exec(ctx)
		return err
	})
}

func (s *Store) recoverUploads(ctx context.Context) error {
	var pending []string
	if err := s.db.Reader().NewRaw("SELECT id FROM objects WHERE sha256 IS NULL").Scan(ctx, &pending); err != nil {
		return err
	}
	if len(pending) > 0 {
		// The data directory lock that Open requires means no upload is running.
		if err := s.objects.RemoveStaging(ctx); err != nil {
			return err
		}
	}
	for _, id := range pending {
		if err := s.discard(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) discard(ctx context.Context, id string) error {
	if err := s.objects.Delete(ctx, id); err != nil {
		return err
	}
	return s.release(ctx, id)
}

func (s *Store) release(ctx context.Context, id string) error {
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		_, err := tx.NewRaw("DELETE FROM objects WHERE id = ? AND sha256 IS NULL", id).Exec(ctx)
		return err
	})
}

// Collect releases only unpublished objects retired by the sweep. A crash
// before release leaves the same marker as an interrupted upload.
func (s *Store) Collect(ctx context.Context, id string) error {
	var pending bool
	if err := s.db.Reader().NewRaw("SELECT EXISTS(SELECT 1 FROM objects WHERE id=? AND sha256 IS NULL)", id).Scan(ctx, &pending); err != nil || !pending {
		return err
	}
	return s.discard(ctx, id)
}
