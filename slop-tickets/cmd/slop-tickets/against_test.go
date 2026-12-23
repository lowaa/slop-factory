package main

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/client"
	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// serverEnv names the slop-tickets program TestAgainst runs against.
const serverEnv = "SLOP_TICKETS_TEST_SERVER"

// TestAgainst runs this checkout's client against another build's server.
// v1_test.go also copies this file into an older checkout, to run that
// one's client, so it may use only what both have.
func TestAgainst(t *testing.T) {
	t.Parallel()
	bin := os.Getenv(serverEnv)
	if bin == "" {
		t.Skip(serverEnv + " isn't set: v1_test.go sets it")
	}
	against(t, bin)
}

func against(t *testing.T, bin string) {
	t.Helper()
	backend := func(t *testing.T, cfg *tickets.Config) conformance.Backend { return newProgram(t, bin, cfg) }
	t.Run("contract", func(t *testing.T) {
		t.Parallel()
		conformance.Run(t, backend)
		conformance.RunTotalOrder(t, backend)
	})
	t.Run("refused calls", func(t *testing.T) {
		t.Parallel()
		p := newProgram(t, bin, &tickets.Config{})
		_, err := p.with(t, "slt_00").WhoAmI(t.Context())
		require.ErrorIs(t, err, api.ErrUnauthenticated)
		c := p.client(t, "m1")
		_, err = c.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: "x", Body: strings.Repeat("x", 5<<20)})
		require.ErrorIs(t, err, tickets.ErrOutcomeUnknown, "too large, which neither build has a code for in the other's terms")
		once := tickets.WithRequestID(t.Context(), "once")
		_, err = c.Create(once, ident.UserPrincipal(), &tickets.NewTicket{Title: "x"})
		require.NoError(t, err)
		_, err = c.Create(once, ident.UserPrincipal(), &tickets.NewTicket{Title: "y"})
		require.ErrorIs(t, err, tickets.ErrRequestReused)
	})
	t.Run("a feed across a restart", func(t *testing.T) {
		t.Parallel()
		p := newProgram(t, bin, &tickets.Config{})
		c := p.client(t, "m1")
		require.NoError(t, c.Start(t.Context(), ""))
		for _, title := range []string{"before", "after"} {
			made, err := c.Create(t.Context(), ident.UserPrincipal(), &tickets.NewTicket{Title: title})
			require.NoError(t, err)
			assert.Equal(t, made.ID, (<-c.Events()).Ticket)
			p.stop()
			p.start(t)
		}
		require.ErrorIs(t, p.client(t, "m2").Start(t.Context(), "junk"), tickets.ErrInvalidCursor)
	})
}

// program is another build's server, running over a database of its own.
type program struct {
	bin, db, address string
	urgent           bool
	stop             func()

	mu      sync.Mutex
	secrets map[ident.MachineID]string
}

func newProgram(t *testing.T, bin string, cfg *tickets.Config) *program {
	t.Helper()
	p := &program{bin: bin, db: filepath.Join(t.TempDir(), "tickets.db"), address: "127.0.0.1:0",
		urgent: cfg.AgentsMaySetUrgent, secrets: map[ident.MachineID]string{}}
	p.start(t)
	t.Cleanup(func() { p.stop() })
	return p
}

var serving = regexp.MustCompile(`msg="serving tickets" address=(\S+)`)

func (p *program) start(t *testing.T) {
	t.Helper()
	cmd := exec.Command(p.bin, "serve", "--db", p.db, "--listen", p.address, "--agents-may-set-urgent="+strconv.FormatBool(p.urgent)) // #nosec G204 -- built by the test
	stderr, err := cmd.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	lines := bufio.NewScanner(stderr)
	address := ""
	for address == "" && lines.Scan() {
		if m := serving.FindStringSubmatch(lines.Text()); m != nil {
			address = m[1]
		}
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		for lines.Scan() { // so that it never waits to log
			continue
		}
	}()
	p.stop = sync.OnceFunc(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		<-read
		_ = cmd.Wait()
	})
	if address == "" {
		p.stop()
		require.FailNow(t, "the server didn't start")
	}
	p.address = address
}

// client is a client with machine's token, made the first time.
func (p *program) client(t *testing.T, machine ident.MachineID) *client.Client {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.secrets[machine] == "" {
		out, err := exec.Command(p.bin, "token", "create", "--db", p.db, "--user", "aaron", "--machine", string(machine)).Output() // #nosec G204 -- as above
		require.NoError(t, err)
		p.secrets[machine] = strings.TrimSpace(string(out))
	}
	return p.with(t, p.secrets[machine])
}

func (p *program) with(t *testing.T, secret string) *client.Client {
	t.Helper()
	c, err := client.New(&client.Options{
		URL: "http://" + p.address, Token: func() (string, error) { return secret, nil }, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Open implements conformance.Backend.
func (p *program) Open(t *testing.T) tickets.TicketingSystem {
	t.Helper()
	return &machines{Client: p.client(t, "m1"), on: func(m ident.MachineID) *client.Client { return p.client(t, m) }}
}

// machines is the server's machines as the suite sees them: one system,
// whose claims each go through the machine they name.
type machines struct {
	*client.Client
	on func(ident.MachineID) *client.Client
}

func (m *machines) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, on *tickets.Machine) (*tickets.Ticket, error) {
	if on.ID == "" {
		return m.Client.Claim(ctx, by, id, on)
	}
	return m.on(on.ID).Claim(ctx, by, id, on)
}

func (m *machines) Release(ctx context.Context, by ident.Principal, id ident.TicketID, on ident.MachineID) (*tickets.Ticket, error) {
	if on == "" {
		return m.Client.Release(ctx, by, id, on)
	}
	return m.on(on).Release(ctx, by, id, on)
}
