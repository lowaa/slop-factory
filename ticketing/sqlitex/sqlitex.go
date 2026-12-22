// Package sqlitex is the repo's wrapper over SQLite: it opens a database
// file with the pragmas every slop-bot database needs, runs that database's
// embedded goose migrations, and gives its stores two ways in: Write, the
// one path every write takes, and the read-only Reader and Read. state.db
// and the local tickets db both go through it, so the rules below hold for
// both.
package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	"github.com/pressly/goose/v3"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"

	// The pure-Go driver: no cgo, so the binary cross-compiles for macOS.
	_ "modernc.org/sqlite"
)

var (
	// ErrNewerSchema is returned when the file was migrated by a newer
	// slop-bot than this one. Running on would mean writing through a schema
	// this binary doesn't know, so Open refuses instead.
	ErrNewerSchema = errors.New("sqlitex: database schema is newer than this binary")
	// ErrNestedWrite is a Write started inside another Write on the same
	// DB. The inner one would wait for the outer to finish, and the outer
	// for the inner: a deadlock, refused instead.
	ErrNestedWrite = errors.New("sqlitex: a write transaction inside another on the same database")
)

// busyTimeoutMillis is how long a connection waits on another's write lock
// before failing with SQLITE_BUSY. This process's writes queue in Write
// instead, so this only covers another process writing to the same file.
const busyTimeoutMillis = 5000

// maxReaders bounds the read pool. WAL lets readers run beside the one
// writer; more connections than this buys nothing for a single-process
// daemon.
const maxReaders = 4

// Options configures Open.
type Options struct {
	// Path is the database file. Its directory is created (0700) if missing.
	Path string
	// Migrations holds the goose .sql files at its root.
	Migrations fs.FS
	// Logger receives migration progress. Required.
	Logger *slog.Logger
	// Durable syncs every commit to disk (synchronous=FULL), for user data:
	// a commit the event feed has already delivered must survive a power
	// loss. Operational state can rebuild, so it keeps the faster NORMAL.
	Durable bool
	// OnWriteQueued, when set, is called by a Write about to queue behind
	// another: a test's proof that a write queued here, rather than at
	// SQLite's lock.
	OnWriteQueued func()
	// QueryHook, when set, sees every statement: a test's way to fail one,
	// or to hold a write open.
	QueryHook bun.QueryHook
}

// Q is the query builders a store's SQL runs through: a write
// transaction's (*Tx), a read transaction's, or the read pool's (Reader).
type Q interface {
	NewSelect() *bun.SelectQuery
	NewInsert() *bun.InsertQuery
	NewUpdate() *bun.UpdateQuery
	NewDelete() *bun.DeleteQuery
	NewRaw(query string, args ...any) *bun.RawQuery
}

// DB is an open, migrated database. Close it when done.
//
// It holds two pools over the one file. Writes go through a single
// connection, one Write at a time: SQLite admits one writer at a time
// whatever this does, and left to busy_timeout, concurrent writers poll for
// its lock, unfairly, so under load one can wait out the timeout and fail
// with SQLITE_BUSY however briefly each holds the lock. Queued here, they
// take turns in order, for as long as their ctx allows. Reads go through a
// pool whose connections are query_only, so a read can't write by mistake,
// past the queue.
type DB struct {
	write *bun.DB
	read  *bun.DB
	// writer admits one Write at a time.
	writer   chan struct{}
	onQueued func()
}

// writingKey marks a ctx as inside a Write on db, so a nested one is
// refused rather than left to deadlock.
type writingKey struct{ db *DB }

// Tx is a write transaction's queries, inside Write.
type Tx struct {
	tx          bun.Tx
	afterCommit []func()
}

var (
	_ Q = (*Tx)(nil)
	_ Q = (*bun.DB)(nil)
	_ Q = bun.Tx{}
)

func (t *Tx) NewSelect() *bun.SelectQuery { return t.tx.NewSelect() }
func (t *Tx) NewInsert() *bun.InsertQuery { return t.tx.NewInsert() }
func (t *Tx) NewUpdate() *bun.UpdateQuery { return t.tx.NewUpdate() }
func (t *Tx) NewDelete() *bun.DeleteQuery { return t.tx.NewDelete() }

func (t *Tx) NewRaw(query string, args ...any) *bun.RawQuery { return t.tx.NewRaw(query, args...) }

// AfterCommit runs f once the transaction has committed, and never if it
// rolls back: how a store wakes the followers of what the transaction
// wrote without waking them for a write that didn't happen.
func (t *Tx) AfterCommit(f func()) { t.afterCommit = append(t.afterCommit, f) }

// Write runs fn in a write transaction, queued behind any other Write on d
// for as long as ctx allows, and commits it if fn returns nil. It is the
// only way to write: a store's single statements go through it too. fn
// must not start another Write on d (ErrNestedWrite); a Read inside it sees
// what was committed before this transaction, not what fn wrote.
func (d *DB) Write(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	if ctx.Value(writingKey{d}) != nil {
		return ErrNestedWrite
	}
	tx, err := d.runWrite(ctx, fn)
	if err != nil {
		return err
	}
	for _, f := range tx.afterCommit {
		f()
	}
	return nil
}

func (d *DB) runWrite(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) (*Tx, error) {
	if err := d.takeWriter(ctx); err != nil {
		return nil, err
	}
	defer func() { <-d.writer }()
	tx := &Tx{}
	err := d.write.RunInTx(context.WithValue(ctx, writingKey{d}, true), nil, func(ctx context.Context, btx bun.Tx) error {
		tx.tx = btx
		return fn(ctx, tx)
	})
	return tx, err
}

func (d *DB) takeWriter(ctx context.Context) error {
	select {
	case d.writer <- struct{}{}:
		return nil
	default:
	}
	if d.onQueued != nil {
		d.onQueued()
	}
	select {
	case d.writer <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("sqlitex: waiting to write: %w", ctx.Err())
	}
}

// Read runs fn in a read transaction, so what it reads in several queries
// comes from one state of the database. It doesn't queue: WAL lets it read
// beside the writer.
func (d *DB) Read(ctx context.Context, fn func(ctx context.Context, q Q) error) error {
	return d.read.RunInTx(ctx, &sql.TxOptions{ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

// Reader is the read pool, for a read that is one statement. It can't
// write: its connections are query_only.
func (d *DB) Reader() Q { return d.read }

// Open opens (creating if needed) the database at opts.Path, applies any
// pending migrations from opts.Migrations, and refuses a database migrated
// past what opts.Migrations knows.
func Open(ctx context.Context, opts *Options) (*DB, error) {
	if opts == nil || opts.Path == "" || opts.Migrations == nil || opts.Logger == nil {
		return nil, errors.New("sqlitex: Open needs Path, Migrations and Logger")
	}
	if err := os.MkdirAll(filepath.Dir(opts.Path), 0o700); err != nil {
		return nil, fmt.Errorf("sqlitex: creating %s: %w", filepath.Dir(opts.Path), err)
	}
	writeDB, err := sql.Open("sqlite", dsn(opts.Path, opts.Durable, false))
	if err != nil {
		return nil, fmt.Errorf("sqlitex: opening %s: %w", opts.Path, err)
	}
	// One connection: Write's queue is the only way to it. Migrations run
	// on it too, so one that turns foreign keys off around a table rebuild
	// does so on the connection that rebuilds.
	writeDB.SetMaxOpenConns(1)
	if err := migrate(ctx, writeDB, opts); err != nil {
		_ = writeDB.Close()
		return nil, err
	}
	readDB, err := sql.Open("sqlite", dsn(opts.Path, opts.Durable, true))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("sqlitex: opening %s: %w", opts.Path, err)
	}
	readDB.SetMaxOpenConns(maxReaders)
	db := &DB{
		write:    bun.NewDB(writeDB, sqlitedialect.New()),
		read:     bun.NewDB(readDB, sqlitedialect.New()),
		writer:   make(chan struct{}, 1),
		onQueued: opts.OnWriteQueued,
	}
	if opts.QueryHook != nil {
		db.write = db.write.WithQueryHook(opts.QueryHook)
		db.read = db.read.WithQueryHook(opts.QueryHook)
	}
	return db, nil
}

// Close releases both pools.
func (d *DB) Close() error { return errors.Join(d.read.Close(), d.write.Close()) }

// dsn sets the pragmas on every connection a pool opens, not just the
// first: foreign keys, busy_timeout and query_only are per connection in
// SQLite. _txlock=immediate takes the write lock at BEGIN, so a write
// transaction waits on busy_timeout (when another process holds the lock)
// instead of failing at its first write. Read transactions begin deferred
// whatever it says: the driver honours sql.TxOptions.ReadOnly.
func dsn(path string, durable, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis))
	sync := "NORMAL"
	if durable {
		sync = "FULL"
	}
	q.Add("_pragma", "synchronous("+sync+")")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	}
	q.Set("_txlock", "immediate")
	// Escaped as a URI: the driver opens with SQLITE_OPEN_URI, where an
	// unescaped ?, # or %XX in the path would cut it short or change it.
	u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	return u.String()
}

func migrate(ctx context.Context, sqldb *sql.DB, opts *Options) error {
	p, err := goose.NewProvider(goose.DialectSQLite3, sqldb, opts.Migrations,
		goose.WithDisableGlobalRegistry(true),
		goose.WithSlog(opts.Logger),
	)
	if err != nil {
		return fmt.Errorf("sqlitex: loading migrations: %w", err)
	}
	current, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("sqlitex: reading schema version of %s: %w", opts.Path, err)
	}
	if latest := latestVersion(p); current > latest {
		return fmt.Errorf("%w: %s is at version %d, this binary knows up to %d",
			ErrNewerSchema, opts.Path, current, latest)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("sqlitex: migrating %s: %w", opts.Path, err)
	}
	return nil
}

func latestVersion(p *goose.Provider) int64 {
	var latest int64
	for _, s := range p.ListSources() {
		latest = max(latest, s.Version)
	}
	return latest
}

// ReadFile inspects one existing database without creating or migrating it.
func ReadFile(ctx context.Context, path string, fn func(context.Context, Q) error) error {
	return withExisting(path, func(raw *sql.DB) error {
		db := bun.NewDB(raw, sqlitedialect.New())
		return db.RunInTx(ctx, &sql.TxOptions{ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error { return fn(ctx, tx) })
	})
}

// WriteFile takes an immediate, durable transaction on an existing file.
// Maintenance spanning multiple stores must take their locks in a fixed
// order and journal progress. Each file commits independently in WAL mode.
func WriteFile(ctx context.Context, path string, fn func(context.Context, Q) error) error {
	return withFile(dsn(path, true, false)+"&mode=rw", func(raw *sql.DB) error {
		db := bun.NewDB(raw, sqlitedialect.New())
		return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error { return fn(ctx, tx) })
	})
}

func withFile(uri string, fn func(*sql.DB) error) error {
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	return errors.Join(fn(db), db.Close())
}
