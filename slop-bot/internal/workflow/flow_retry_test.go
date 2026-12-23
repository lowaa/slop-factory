package workflow

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type zzSlow struct {
	tickets.TicketingSystem
	entered, release chan struct{}
}

func (z zzSlow) GetWorkflow(context.Context, ident.TicketID) (*tickets.Workflow, error) {
	return nil, tickets.ErrNotFound
}
func (z zzSlow) ChangeWorkflow(context.Context, ident.Principal, ident.TicketID, *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	close(z.entered)
	<-z.release
	return nil, errors.New("late")
}

// The scheduler's loop calls RetryTicket for each feed event.
func TestRetryTicketIgnoresItsContext(t *testing.T) {
	st, err := state.Open(t.Context(), &state.Options{Path: filepath.Join(t.TempDir(), "s.db"), Logger: slog.New(slog.DiscardHandler), Clock: clock.NewFake(time.Unix(1, 0))})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	z := zzSlow{entered: make(chan struct{}), release: make(chan struct{})}
	e := New(Options{Tickets: z, Journal: st.WorkflowJournal, Logger: slog.New(slog.DiscardHandler)})
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		_, _ = e.Change(context.Background(), ident.UserPrincipal(), "1", &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
	}()
	<-z.entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	back := make(chan struct{})
	go func() { e.RetryTicket(ctx, "1"); close(back) }()
	select {
	case <-back:
	case <-time.After(2 * time.Second):
		t.Error("RetryTicket is stuck behind another call's network request with its context cancelled")
	}
	close(z.release)
	<-changed
	<-back
}
