package reads

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type Service struct {
	Generation  func() string
	Status      func(context.Context) (*api.Status, error)
	Detail      func(context.Context, ident.TicketID) (*api.Ticket, error)
	Summaries   func(context.Context, []*tickets.Ticket) []api.Ticket
	Debt        func(context.Context) ([]api.Debt, error)
	Current     func() *config.Config
	Loaded      func(string) bool
	Now         func() time.Time
	Tickets     tickets.Lister
	Completions backends.Completions
	Messages    *state.Messages
	Agents      *state.Agents
	Grants      *state.MergeGrants
	Events      *state.Events
	Transcripts *store.Library
}

func pageSize(size uint32) int {
	if size == 0 {
		return 50
	}
	return int(min(size, 100))
}

var errStale = errors.New("cursor expired")

// Never forward store, forge or harness errors to a browser.
func rpcError(err error) error {
	switch {
	case errors.Is(err, errStale), errors.Is(err, state.ErrCursorPruned):
		return connect.NewError(connect.CodeOutOfRange, errors.New("cursor expired, fetch a new snapshot"))
	case errors.Is(err, tickets.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid request"))
	case errors.Is(err, state.ErrNotFound), errors.Is(err, tickets.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("not found"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	default:
		return connect.NewError(connect.CodeUnavailable, errors.New("read unavailable"))
	}
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func optional(t *time.Time) string {
	if t == nil {
		return ""
	}
	return stamp(*t)
}
