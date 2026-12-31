package conversation

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
)

//go:embed *.sql
var migrations embed.FS

var (
	ErrInvalid  = errors.New("conversation: invalid input")
	ErrMissing  = errors.New("conversation: not found")
	ErrConflict = errors.New("conversation: request ID already used with different content")
)

type Service struct {
	db      *sqlitex.DB
	clock   clock.Clock
	Changes *sqlitex.Notifier
}

func Open(ctx context.Context, p *paths.Paths, clk clock.Clock, log *slog.Logger) (*Service, error) {
	if clk == nil {
		return nil, ErrInvalid
	}
	db, err := sqlitex.Open(ctx, &sqlitex.Options{Path: p.ConversationsDB(), Logger: log, Migrations: migrations, Durable: true})
	if err != nil {
		return nil, err
	}
	return &Service{db, clk, sqlitex.NewNotifier()}, nil
}

func (s *Service) Close() error { return s.db.Close() }

// UseTicketStore is state.UseTicketStore for conversations.db.
func (s *Service) UseTicketStore(ctx context.Context, store string) error {
	return state.UseTicketStore(ctx, s.db, store)
}

type Scope struct {
	Kind   string
	Target string
}

const (
	Global     = "global"
	Repository = "repository"
	Ticket     = "ticket"
	Developer  = "developer"
	Management = "management"
)

func (scope Scope) Valid() bool {
	switch scope.Kind {
	case Global:
		return scope.Target == ""
	case Repository:
		return config.CheckRepoName(scope.Target) == nil
	case Ticket:
		return ident.CheckTicketID(ident.TicketID(scope.Target)) == nil
	default:
		return false
	}
}

type Settings struct {
	Harness   string
	Model     string
	Effort    string
	Directory string
	Mode      string
	Options   map[string]string
}

func validText(v string) bool { return utf8.ValidString(v) && !strings.ContainsRune(v, 0) }

func (v Settings) encode() (string, error) {
	if v.Mode == "" {
		v.Mode = Developer
	}
	if v.Mode != Developer && v.Mode != Management || strings.TrimSpace(v.Harness) == "" {
		return "", ErrInvalid
	}
	for _, field := range []string{v.Harness, v.Model, v.Directory, v.Effort} {
		if !validText(field) {
			return "", ErrInvalid
		}
	}
	for k, val := range v.Options {
		if !validText(k) || !validText(val) {
			return "", ErrInvalid
		}
	}
	data, err := json.Marshal(v)
	return string(data), err
}

type New struct {
	RequestID, Fingerprint string
	Scope                  Scope
	Title                  string
	// Unnamed is a Title that only stands in for a name.
	Unnamed  bool
	Settings Settings
}

type Conversation struct {
	ID                     int64
	Scope                  string
	Target                 string
	Title                  string
	Settings               Settings `bun:",type:json"`
	NativeID               string
	Pinned, Archived, Live bool
	Unnamed                bool
	CreatedAt, Activity    int64
}

func validTitle(title string) bool {
	return validText(title) && strings.TrimSpace(title) != "" && !strings.ContainsAny(title, "\r\n")
}

// Creation checks retries before the caller validates dynamic launch
// settings. Create repeats the lookup under the writer lock for races.
func (s *Service) Creation(ctx context.Context, in *New) (*Conversation, error) {
	var row Conversation
	found, err := creation(ctx, s.db.Reader(), in, &row)
	if !found || err != nil {
		return nil, err
	}
	return &row, nil
}

func creation(ctx context.Context, q sqlitex.Q, in *New, row *Conversation) (bool, error) {
	if in.RequestID == "" {
		return false, nil
	}
	var receipt struct {
		ConversationID int64
		Fingerprint    string
	}
	found, err := sqlitex.ScanOne(ctx, q.NewRaw("SELECT conversation_id,fingerprint FROM chat_creations WHERE request_id=? UNION ALL SELECT 0,'' FROM retired_creations WHERE request_id=?", in.RequestID, in.RequestID), &receipt)
	if !found || err != nil {
		return false, err
	}
	if receipt.ConversationID == 0 || receipt.Fingerprint != in.Fingerprint {
		return false, ErrConflict
	}
	return true, q.NewRaw("SELECT * FROM conversations WHERE id=?", receipt.ConversationID).Scan(ctx, row)
}

func (s *Service) Create(ctx context.Context, in *New) (*Conversation, error) {
	if !in.Scope.Valid() || !validTitle(in.Title) {
		return nil, ErrInvalid
	}
	settings, err := in.Settings.encode()
	if err != nil {
		return nil, err
	}
	var row Conversation
	err = s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		if found, err := creation(ctx, tx, in, &row); found || err != nil {
			return err
		}
		now := s.clock.Now().UnixNano()
		err := tx.NewRaw(`INSERT INTO conversations(scope,target,title,unnamed,settings,created_at,activity)
            VALUES (?,?,?,?,?,?,?) RETURNING *`, in.Scope.Kind, in.Scope.Target, in.Title, in.Unnamed, settings, now, now).Scan(ctx, &row)
		if err != nil || in.RequestID == "" {
			return err
		}
		_, err = tx.NewRaw("INSERT INTO chat_creations(request_id,fingerprint,conversation_id) VALUES(?,?,?)", in.RequestID, in.Fingerprint, row.ID).Exec(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) Get(ctx context.Context, id int64) (*Conversation, error) {
	return get(ctx, s.db.Reader(), id)
}

func get(ctx context.Context, q sqlitex.Q, id int64) (*Conversation, error) {
	var row Conversation
	found, err := sqlitex.ScanOne(ctx, q.NewRaw("SELECT * FROM conversations WHERE id=?", id), &row)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrMissing
	}
	return &row, nil
}

// Change only touches supplied fields so independent edits from different
// tabs cannot undo each other. A non-nil empty NativeID forgets resume state.
type Change struct {
	Title *string
	// IfUnnamed has a conversation with a name of its own left as it is, with
	// ErrUnavailable.
	IfUnnamed              bool
	Pinned, Archived, Live *bool
	NativeID               *string
	Settings               *Settings
}

// allows reports whether a conversation can have a change as it is now.
func allows(ctx context.Context, tx *sqlitex.Tx, id int64, c *Change) error {
	needsIdle := c.Settings != nil || c.Archived != nil
	if !needsIdle && !c.IfUnnamed {
		return nil
	}
	row, err := get(ctx, tx, id)
	if err != nil {
		return err
	}
	if (needsIdle && row.Live) || (c.IfUnnamed && !row.Unnamed) {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) Update(ctx context.Context, id int64, c *Change) error {
	if c.Title != nil && !validTitle(*c.Title) || c.NativeID != nil && !validText(*c.NativeID) {
		return ErrInvalid
	}
	var settings *string
	if c.Settings != nil {
		v, err := c.Settings.encode()
		if err != nil {
			return err
		}
		settings = &v
	}
	return s.db.Write(ctx, func(ctx context.Context, tx *sqlitex.Tx) error {
		tx.AfterCommit(s.Changes.Notify)
		if err := allows(ctx, tx, id, c); err != nil {
			return err
		}
		found, err := sqlitex.ScanOne(ctx, tx.NewRaw(`UPDATE conversations SET
            title=coalesce(?,title), unnamed=unnamed AND ? IS NULL, pinned=coalesce(?,pinned), archived=coalesce(?,archived),
            live=coalesce(?,live), settings=coalesce(?,settings),
            native_id=coalesce(?,CASE WHEN json_extract(settings,'$.Harness')<>json_extract(?,'$.Harness')
                OR json_extract(settings,'$.Directory')<>json_extract(?,'$.Directory')
                THEN '' ELSE native_id END)
            WHERE id=? RETURNING id`, c.Title, c.Title, c.Pinned, c.Archived, c.Live, settings, c.NativeID, settings, settings, id), &id)
		if err == nil && !found {
			return ErrMissing
		}
		return err
	})
}
