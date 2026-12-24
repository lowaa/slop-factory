package server_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/slop-tickets/internal/server"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// rig is a database file and the server over it, on a real port.
type rig struct {
	path string
	cfg  tickets.Config
	hold *holder
	// clock is the server's.
	clock clock.Clock

	store *local.System
	url   string
	stop  func()

	mu      sync.Mutex
	secrets map[ident.MachineID]string
}

func newRig(t *testing.T, cfg *tickets.Config) *rig {
	t.Helper()
	r := &rig{path: filepath.Join(t.TempDir(), "tickets.db"), cfg: *cfg, hold: &holder{}, clock: clock.Real{}, secrets: map[ident.MachineID]string{}}
	r.start(t, "127.0.0.1:0")
	return r
}

func (r *rig) start(t *testing.T, address string) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	store, err := local.Open(context.Background(), &local.Options{Path: r.path, Config: r.cfg, Logger: log, Clock: clock.Real{}, QueryHook: r.hold, RequestRetention: server.Keep})
	require.NoError(t, err)
	s, err := server.New(&server.Options{Store: store, Logger: log, Clock: r.clock})
	require.NoError(t, err)
	l, err := server.Listen(context.Background(), address)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, l) }()
	r.store, r.url = store, "http://"+l.Addr().String()
	r.stop = sync.OnceFunc(func() {
		cancel()
		require.NoError(t, <-served)
		require.NoError(t, store.Close())
	})
	t.Cleanup(func() { r.stop() })
}

// restart stops the server and starts another over the same file, at the
// same address.
func (r *rig) restart(t *testing.T) {
	t.Helper()
	r.stop()
	r.start(t, strings.TrimPrefix(r.url, "http://"))
}

// secret is machine's token, made the first time.
func (r *rig) secret(t *testing.T, machine ident.MachineID) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.secrets[machine]; ok {
		return s
	}
	secret, hash := server.NewToken()
	_, err := r.store.AddToken(context.Background(), &local.Token{User: "aaron", Machine: machine}, hash)
	require.NoError(t, err)
	r.secrets[machine] = secret
	return secret
}

// client is a client with machine's token.
func (r *rig) client(t *testing.T, machine ident.MachineID) *client.Client {
	t.Helper()
	return r.clientWith(t, r.secret(t, machine))
}

func (r *rig) clientWith(t *testing.T, secret string) *client.Client {
	t.Helper()
	c, err := client.New(&client.Options{
		URL: r.url, Token: func() (string, error) { return secret, nil }, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// holder holds one write open once it has recorded its event, which is the
// last thing a comment does before it commits.
type holder struct {
	mu            sync.Mutex
	held, release chan struct{}
}

func (*holder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context { return ctx }

func (h *holder) AfterQuery(_ context.Context, e *bun.QueryEvent) {
	if !strings.HasPrefix(e.Query, `INSERT INTO "events"`) {
		return
	}
	h.mu.Lock()
	held, release := h.held, h.release
	h.held = nil
	h.mu.Unlock()
	if held != nil {
		close(held)
		<-release
	}
}

// fleet is the user's machines as the suite sees them: one system, whose
// claims each go through the machine they name. Everything else, the
// agents' calls included, goes through m1, which the suite has claim their
// tickets.
type fleet struct {
	*client.Client
	on func(ident.MachineID) *client.Client
}

func (f *fleet) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, m *tickets.Machine) (*tickets.Ticket, error) {
	return f.on(m.ID).Claim(ctx, by, id, m)
}

func (f *fleet) Release(ctx context.Context, by ident.Principal, id ident.TicketID, m ident.MachineID) (*tickets.Ticket, error) {
	return f.on(m).Release(ctx, by, id, m)
}

func (f *fleet) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, m ident.MachineID, p *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	return f.on(m).RecordWorkflowProgress(ctx, by, id, m, p)
}

// Open implements conformance.Backend.
func (r *rig) Open(t *testing.T) tickets.TicketingSystem {
	t.Helper()
	m1 := r.client(t, "m1")
	return &fleet{Client: m1, on: func(m ident.MachineID) *client.Client {
		if m == "" || m == "m1" {
			return m1
		}
		return r.client(t, m)
	}}
}

// HoldComment implements conformance.WriteHolder.
func (r *rig) HoldComment(t *testing.T, sys tickets.TicketingSystem, ticket ident.TicketID, body string) func() error {
	t.Helper()
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	r.hold.mu.Lock()
	r.hold.held, r.hold.release = held, release
	r.hold.mu.Unlock()
	go func() {
		_, err := sys.Comment(context.Background(), ident.UserPrincipal(), ticket, body)
		done <- err
	}()
	<-held
	return func() error {
		close(release)
		return <-done
	}
}

// SerialisesWrites implements conformance.WriteHolder: SQLite has one writer.
func (*rig) SerialisesWrites() bool { return true }

var _ conformance.WriteHolder = (*rig)(nil)

func backend(t *testing.T, cfg *tickets.Config) conformance.Backend { return newRig(t, cfg) }

// The whole contract, over the network.
func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, backend)
	conformance.RunSharing(t, backend)
	conformance.RunReleases(t, backend)
	conformance.RunDependents(t, backend)
	conformance.RunDependentsRetried(t, backend)
	conformance.RunStores(t, backend)
}

func TestConformanceTotalOrder(t *testing.T) {
	t.Parallel()
	conformance.RunTotalOrder(t, backend)
}

func TestListWorkflowsOverTheWire(t *testing.T) {
	t.Parallel()
	r := newRig(t, &tickets.Config{})
	sys := r.Open(t)
	tk, err := sys.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "open"})
	require.NoError(t, err)
	_, err = sys.ImportWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
		Ticket: tk.ID, Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask},
	})
	require.NoError(t, err)
	rows, err := sys.ListWorkflows(t.Context(), false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, tk.ID, rows[0].Ticket)
}
