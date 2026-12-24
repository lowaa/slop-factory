// Package remote works from a slop-tickets server: its client, with what a
// slop-bot adds. It checks that the token is this machine's, makes a write
// again when the answer is lost, under the same request id, and says how
// long the server has been away.
//
// Whatever keeps the server from answering, a refused token included, is
// tickets.ErrUnreachable: it says nothing about the ticket, so callers wait
// or refuse, and never take it for the ticket's own state.
package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	// callTimeout bounds one call, so that a server which accepts and never
	// answers holds nobody up for long.
	callTimeout = 5 * time.Second
	// DefaultRetryFor is how long a write is made again before it is given
	// back. It has to fit in the time the CLI waits for the daemon.
	DefaultRetryFor = 8 * time.Second
	retryFirst      = 250 * time.Millisecond
	retryMost       = 2 * time.Second
	// restFor is how long reads fail at once after one found no server: a
	// status makes several, and each would wait to find out again.
	restFor = 2 * time.Second
	// feedRetry is how often a feed that couldn't start is tried again.
	feedRetry = 5 * time.Second
)

// ErrWrongToken is a token that isn't this machine's.
var ErrWrongToken = errors.New("the token isn't this machine's")

// Writes names unanswered writes, durably (state.TicketWrites).
type Writes interface {
	Begin(ctx context.Context, fingerprint string) (id string, earlier bool, err error)
	End(ctx context.Context, id string) error
}

// Options configures Open.
type Options struct {
	URL, TokenFile string
	// User and Machine are who the token must speak for.
	User    tickets.UserID
	Machine ident.MachineID
	Writes  Writes
	Logger  *slog.Logger
	Clock   clock.Clock
	// RetryFor is DefaultRetryFor when zero.
	RetryFor time.Duration
}

// System is the server's tickets. Close it when done.
type System struct {
	o *Options
	c *client.Client

	mu sync.Mutex
	// verified is the last token the server said is this machine's.
	verified token
	// store is the store id the server gave with it: "" from a server
	// older than store ids, until a restart asks again.
	store ident.StoreID
	// away is why the last read found no server, until rest.
	away error
	rest time.Time
	// begun is whether the feed is started, or being started.
	begun bool
	// feed is the feed's own trouble starting; the client's Health has the
	// rest.
	feed tickets.FeedHealth

	stop     context.CancelFunc
	stopped  context.Context
	starting sync.WaitGroup
}

var (
	_ tickets.TicketingSystem = (*System)(nil)
	_ tickets.Stores          = (*System)(nil)
)

// Open makes the system. It doesn't need the server to be up.
func Open(o *Options) (*System, error) {
	opts := *o
	if opts.RetryFor == 0 {
		opts.RetryFor = DefaultRetryFor
	}
	c, err := client.New(&client.Options{
		URL: o.URL, Logger: o.Logger, Clock: o.Clock,
		Token: func() (string, error) {
			t, err := readToken(o.TokenFile)
			if err != nil {
				return "", unreachable(err)
			}
			return string(t), nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("ticketing.url: %w", err)
	}
	s := &System{o: &opts, c: c}
	s.stopped, s.stop = context.WithCancel(context.Background())
	return s, nil
}

// Close stops the feed and drops the connections.
func (s *System) Close() error {
	return errors.Join(s.Stop(context.Background()), s.c.Close())
}

// Check asks the server whether it takes this machine's token.
func (s *System) Check(ctx context.Context) error {
	t, err := readToken(s.o.TokenFile)
	if err != nil {
		return unreachable(err)
	}
	s.mu.Lock()
	known := s.verified == t
	s.mu.Unlock()
	if known {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	who, err := s.c.WhoAmI(ctx)
	if err != nil {
		return classify(err, false)
	}
	if who.User != s.o.User || who.Machine != s.o.Machine {
		return unreachable(fmt.Errorf("%w: it is for %s on machine %s, and this is %s on machine %s", ErrWrongToken,
			who.User, who.Machine, s.o.User, s.o.Machine))
	}
	s.mu.Lock()
	s.verified, s.store = t, who.Store
	s.mu.Unlock()
	return nil
}

// StoreOf implements tickets.Stores, from what the server said when it took
// this machine's token. A server upgraded since says the old answer until
// slop-bot restarts, which upgrading slop-bot after the server does.
func (s *System) StoreOf(ctx context.Context, _ ident.TicketID) (ident.StoreID, error) {
	if err := s.Check(ctx); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return checkedStore(s.store)
}

// checkedStore is the store id a server gave, which goes into branch names:
// a server's mistake must not. "" is a server older than store ids.
func checkedStore(id ident.StoreID) (ident.StoreID, error) {
	if id == "" {
		return "", nil
	}
	if err := ident.CheckStoreID(id); err != nil {
		return "", fmt.Errorf("the ticket server's store id: %w", err)
	}
	return id, nil
}

func unreachable(err error) error { return fmt.Errorf("%w: %w", tickets.ErrUnreachable, err) }

// classify makes every failure that isn't the server's judgement of the call
// tickets.ErrUnreachable.
func classify(err error, write bool) error {
	switch {
	case err == nil || errors.Is(err, tickets.ErrUnreachable):
		return err
	case errors.Is(err, api.ErrInternal) && write:
		return fmt.Errorf("%w: %w", tickets.ErrOutcomeUnknown, err)
	case errors.Is(err, api.ErrInternal), errors.Is(err, api.ErrUnauthenticated), errors.Is(err, client.ErrAddress):
		return unreachable(err)
	}
	return err
}

// read makes one read.
func read[T any](ctx context.Context, s *System, call func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	s.mu.Lock()
	away := s.away
	if !s.o.Clock.Now().Before(s.rest) {
		away = nil
	}
	s.mu.Unlock()
	if away != nil {
		return zero, away
	}
	out, err := attempt(ctx, s, false, call)
	if ctx.Err() != nil {
		return out, err // the caller gave up, which says nothing of the server
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.away = nil; errors.Is(err, tickets.ErrUnreachable) {
		s.away, s.rest = err, s.o.Clock.Now().Add(restFor)
	}
	return out, err
}

func attempt[T any](ctx context.Context, s *System, write bool, call func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if err := s.Check(ctx); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	out, err := call(ctx)
	return out, classify(err, write)
}

// once makes a write that would be done twice if it were made twice: the
// name it goes under is kept until it is answered, for whoever makes it
// again. what is all the write says.
func once[T any](ctx context.Context, s *System, what []any, call func(ctx context.Context) (T, error)) (T, error) {
	if tickets.RequestID(ctx) != "" {
		return write(ctx, s, call)
	}
	var zero T
	raw, err := json.Marshal(what)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(raw)
	id, earlier, err := s.o.Writes.Begin(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return zero, err
	}
	out, err := write(tickets.WithRequestID(ctx, id), s, call)
	if errors.Is(err, tickets.ErrOutcomeUnknown) || (earlier && errors.Is(err, tickets.ErrUnreachable)) {
		return out, err
	}
	if endErr := s.o.Writes.End(context.WithoutCancel(ctx), id); endErr != nil {
		// Kept, it would only make the same write within a day count as this one.
		s.o.Logger.Warn("remote: forgetting an answered write", "err", endErr)
	}
	return out, err
}

// write makes a write, again while the server doesn't answer, under one
// request id.
func write[T any](ctx context.Context, s *System, call func(ctx context.Context) (T, error)) (T, error) {
	if tickets.RequestID(ctx) == "" {
		ctx = tickets.WithRequestID(ctx, newID())
	}
	giveUp := s.o.Clock.Now().Add(s.o.RetryFor)
	wait := retryFirst
	var unknown error
	for {
		out, err := attempt(ctx, s, true, call)
		if !errors.Is(err, tickets.ErrUnreachable) {
			return out, err
		}
		if errors.Is(err, tickets.ErrOutcomeUnknown) {
			unknown = err
		} else if unknown != nil {
			// This one was never sent, but one before it may have landed.
			err = unknown
		}
		if s.o.Clock.Now().Add(wait).After(giveUp) {
			return out, err
		}
		select {
		case <-s.o.Clock.After(wait):
		case <-ctx.Done():
			return out, err
		}
		wait = min(2*wait, retryMost)
	}
}

// Get implements tickets.TicketingSystem.
func (s *System) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	return read(ctx, s, func(ctx context.Context) (*tickets.Ticket, error) { return s.c.Get(ctx, id) })
}

// List implements tickets.TicketingSystem.
func (s *System) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	return read(ctx, s, func(ctx context.Context) (*tickets.TicketPage, error) { return s.c.List(ctx, q) })
}

// RecentlyDone is the up to n done tickets that changed last, newest first.
func (s *System) RecentlyDone(ctx context.Context, n int) ([]*tickets.Ticket, error) {
	return read(ctx, s, func(ctx context.Context) ([]*tickets.Ticket, error) { return s.c.RecentlyDone(ctx, n) })
}

// CountOutstandingAgentCreated implements tickets.TicketingSystem.
func (s *System) CountOutstandingAgentCreated(ctx context.Context) (int, error) {
	return read(ctx, s, s.c.CountOutstandingAgentCreated)
}

// Blockers implements tickets.TicketingSystem.
func (s *System) Blockers(ctx context.Context, id ident.TicketID) (*tickets.BlockerSet, error) {
	return read(ctx, s, func(ctx context.Context) (*tickets.BlockerSet, error) { return s.c.Blockers(ctx, id) })
}

// Create implements tickets.TicketingSystem.
func (s *System) Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket) (*tickets.Ticket, error) {
	return once(ctx, s, []any{"create", by, nt}, func(ctx context.Context) (*tickets.Ticket, error) { return s.c.Create(ctx, by, nt) })
}

// Update implements tickets.TicketingSystem.
func (s *System) Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (*tickets.Ticket, error) {
	call := func(ctx context.Context) (*tickets.Ticket, error) { return s.c.Update(ctx, by, id, ch) }
	if ch.Comment != nil {
		return once(ctx, s, []any{"update", by, id, ch}, call)
	}
	// Without a comment, made again it only sets what it set. It mustn't
	// keep its name: a ticket moved back meanwhile has to move again.
	return write(ctx, s, call)
}

// Assign implements tickets.TicketingSystem.
func (s *System) Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID) (*tickets.Ticket, error) {
	return s.AssignVersion(ctx, by, id, assignee, "")
}

// AssignVersion is Assign, refused unless the ticket is still at version.
func (s *System) AssignVersion(ctx context.Context, by ident.Principal, id ident.TicketID, assignee tickets.UserID, version string) (*tickets.Ticket, error) {
	return write(ctx, s, func(ctx context.Context) (*tickets.Ticket, error) {
		return s.c.AssignVersion(ctx, by, id, assignee, version)
	})
}

// Comment implements tickets.TicketingSystem.
func (s *System) Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error) {
	return once(ctx, s, []any{"comment", by, id, body}, func(ctx context.Context) (*tickets.Comment, error) { return s.c.Comment(ctx, by, id, body) })
}

// AddBlocker implements tickets.TicketingSystem.
func (s *System) AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return write(ctx, s, func(ctx context.Context) (*tickets.BlockerChange, error) {
		return s.c.AddBlocker(ctx, by, ticket, blocker)
	})
}

// RemoveBlocker implements tickets.TicketingSystem.
func (s *System) RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error) {
	return write(ctx, s, func(ctx context.Context) (*tickets.BlockerChange, error) {
		return s.c.RemoveBlocker(ctx, by, ticket, blocker)
	})
}

// Claim implements tickets.TicketingSystem.
func (s *System) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	return write(ctx, s, func(ctx context.Context) (*tickets.Ticket, error) { return s.c.Claim(ctx, by, id, machine) })
}

// Release implements tickets.TicketingSystem.
func (s *System) Release(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID) (*tickets.Ticket, error) {
	return write(ctx, s, func(ctx context.Context) (*tickets.Ticket, error) { return s.c.Release(ctx, by, id, machine) })
}

// GetWorkflow implements tickets.TicketingSystem.
func (s *System) GetWorkflow(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error) {
	return read(ctx, s, func(ctx context.Context) (*tickets.Workflow, error) { return s.c.GetWorkflow(ctx, id) })
}

// ListWorkflows implements tickets.TicketingSystem.
func (s *System) ListWorkflows(ctx context.Context, includeFinished bool) ([]*tickets.Workflow, error) {
	return read(ctx, s, func(ctx context.Context) ([]*tickets.Workflow, error) { return s.c.ListWorkflows(ctx, includeFinished) })
}

// EnsureWorkflow implements tickets.TicketingSystem.
func (s *System) EnsureWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	return once(ctx, s, []any{"ensure-workflow", by, w}, func(ctx context.Context) (*tickets.Workflow, error) {
		return s.c.EnsureWorkflow(ctx, by, w)
	})
}

// ImportWorkflow implements tickets.TicketingSystem.
func (s *System) ImportWorkflow(ctx context.Context, by ident.Principal, w *tickets.Workflow) (*tickets.Workflow, error) {
	return once(ctx, s, []any{"import-workflow", by, w}, func(ctx context.Context) (*tickets.Workflow, error) {
		return s.c.ImportWorkflow(ctx, by, w)
	})
}

// ChangeWorkflow implements tickets.TicketingSystem.
func (s *System) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, change *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	return once(ctx, s, []any{"change-workflow", by, id, change}, func(ctx context.Context) (*tickets.WorkflowResult, error) {
		return s.c.ChangeWorkflow(ctx, by, id, change)
	})
}

// RecordWorkflowProgress implements tickets.TicketingSystem.
func (s *System) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, machine ident.MachineID, progress *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	if machine == "" {
		return nil, fmt.Errorf("%w: recording workflow progress needs a machine", tickets.ErrInvalid)
	}
	if machine != s.o.Machine {
		return nil, ErrWrongToken
	}
	return once(ctx, s, []any{"record-workflow-progress", by, id, machine, progress}, func(ctx context.Context) (*tickets.Workflow, error) {
		return s.c.RecordWorkflowProgress(ctx, by, id, machine, progress)
	})
}

// Handled tells the server which events it may prune (client.Client).
func (s *System) Handled(ctx context.Context, upTo tickets.Cursor) error {
	_, err := attempt(ctx, s, false, func(ctx context.Context) (struct{}, error) { return struct{}{}, s.c.Handled(ctx, upTo) })
	return err
}
