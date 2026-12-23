package workflow

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type zzGate struct {
	*local.System
	n             atomic.Int32
	done, release chan struct{}
}

func (z *zzGate) ChangeWorkflow(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.WorkflowChange) (*tickets.WorkflowResult, error) {
	res, err := z.System.ChangeWorkflow(ctx, by, id, ch)
	if z.n.Add(1) == 1 {
		close(z.done)
		<-z.release
	}
	return res, err
}

// The control server takes requests while Manager.Start is still in Resume.
func TestResumeRacesAChangeInFlight(t *testing.T) {
	ctx := context.Background()
	dir, clk, log := t.TempDir(), clock.NewFake(time.Unix(1, 0)), slog.New(slog.DiscardHandler)
	st, err := state.Open(ctx, &state.Options{Path: filepath.Join(dir, "s.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	sys, err := local.Open(ctx, &local.Options{Path: filepath.Join(dir, "t.db"), Logger: log, Clock: clk})
	require.NoError(t, err)
	defer func() { _ = sys.Close() }()
	tk, err := sys.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	_, err = sys.EnsureWorkflow(ctx, ident.UserPrincipal(), &tickets.Workflow{Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
	require.NoError(t, err)
	z := &zzGate{System: sys, done: make(chan struct{}), release: make(chan struct{})}
	e := New(Options{Tickets: z, Journal: st.WorkflowJournal, Deliveries: st.WorkflowDeliveries, Sessions: st.WorkflowSessions, Effects: noEffects{}, Logger: log})
	got := make(chan error, 1)
	go func() {
		_, err := e.Change(ctx, ident.UserPrincipal(), tk.ID, &tickets.WorkflowChange{Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
		got <- err
	}()
	<-z.done
	require.NoError(t, e.Resume(ctx))
	entries, err := st.WorkflowJournal.List(ctx)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "Resume took over an entry whose call is still in flight")
	close(z.release)
	assert.NoError(t, <-got)
}
