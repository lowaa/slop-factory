package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
	"github.com/lowaa/slop-factory/ticketing/conformance"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestMain(m *testing.M) {
	code := m.Run()
	ticketservertest.Remove()
	os.Exit(code)
}

var user = ident.UserPrincipal()

func options(t *testing.T, address, tokenFile string) *Options {
	t.Helper()
	s := state.New(sqlitextest.Open(t, state.Migrations()), clock.Real{})
	t.Cleanup(func() { _ = s.Close() })
	return &Options{
		URL: address, TokenFile: tokenFile, User: "ada", Machine: "m1", Writes: s.Writes,
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{},
	}
}

func open(t *testing.T, o *Options) *System {
	t.Helper()
	s, err := Open(o)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// hosts is the user's machines as the suite sees them: claims go through the
// machine they name, and the rest through m1.
type hosts struct {
	*System
	on func(ident.MachineID) *System
}

func (h *hosts) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, m *tickets.Machine) (*tickets.Ticket, error) {
	return h.on(m.ID).Claim(ctx, by, id, m)
}

func (h *hosts) Release(ctx context.Context, by ident.Principal, id ident.TicketID, m ident.MachineID) (*tickets.Ticket, error) {
	return h.on(m).Release(ctx, by, id, m)
}

func (h *hosts) RecordWorkflowProgress(ctx context.Context, by ident.Principal, id ident.TicketID, m ident.MachineID, p *tickets.WorkflowProgress) (*tickets.Workflow, error) {
	return h.on(m).RecordWorkflowProgress(ctx, by, id, m, p)
}

type backend struct {
	srv    *ticketservertest.Server
	mu     sync.Mutex
	tokens map[ident.MachineID]string
}

func (b *backend) system(t *testing.T, m ident.MachineID) *System {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tokens[m] == "" {
		b.tokens[m] = b.srv.TokenFile("ada", string(m))
	}
	o := options(t, b.srv.URL(), b.tokens[m])
	o.Machine = m
	return open(t, o)
}

func (b *backend) Open(t *testing.T) tickets.TicketingSystem {
	t.Helper()
	m1 := b.system(t, "m1")
	return &hosts{System: m1, on: func(m ident.MachineID) *System {
		if m == "" || m == "m1" {
			return m1
		}
		return b.system(t, m)
	}}
}

// The whole contract, through what slop-bot adds, against the real server.
func TestConformance(t *testing.T) {
	t.Parallel()
	backend := func(t *testing.T, cfg *tickets.Config) conformance.Backend {
		t.Helper()
		return &backend{
			srv:    ticketservertest.New(t, fmt.Sprintf("--agents-may-set-urgent=%t", cfg.AgentsMaySetUrgent)),
			tokens: map[ident.MachineID]string{},
		}
	}
	conformance.Run(t, backend)
	conformance.RunSharing(t, backend)
	conformance.RunReleases(t, backend)
	conformance.RunDependents(t, backend)
	conformance.RunDependentsRetried(t, backend)
	conformance.RunStores(t, backend)
}

// flaky is a proxy that loses what the server answers, or refuses to carry
// the call at all.
type flaky struct {
	*httptest.Server
	lose  atomic.Int32
	calls atomic.Int32
}

func newFlaky(t *testing.T, to string) *flaky {
	t.Helper()
	u, err := url.Parse(to)
	require.NoError(t, err)
	f := &flaky{}
	proxy := httputil.NewSingleHostReverseProxy(u)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/WhoAmI") {
			proxy.ServeHTTP(w, r)
			return
		}
		f.calls.Add(1)
		if f.lose.Add(-1) < 0 {
			proxy.ServeHTTP(w, r)
			return
		}
		proxy.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler) // the connection drops, the write made
	}))
	t.Cleanup(f.Close)
	return f
}

func comments(t *testing.T, s *System, id ident.TicketID) []string {
	t.Helper()
	tk, err := s.Get(t.Context(), id)
	require.NoError(t, err)
	out := []string{}
	for _, c := range tk.Comments {
		out = append(out, c.Body)
	}
	return out
}

func TestAWriteWhoseAnswerIsLostIsMadeOnce(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	f := newFlaky(t, srv.URL())
	s := open(t, options(t, f.URL, srv.TokenFile("ada", "m1")))
	f.lose.Store(1)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "once"})
	require.NoError(t, err)
	f.lose.Store(2)
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.NoError(t, err)
	all, err := tickets.ListAll(t.Context(), s, nil)
	require.NoError(t, err)
	assert.Len(t, all, 1)
	assert.Equal(t, []string{"hello"}, comments(t, s, tk.ID))

	// Answered, it is a new comment when it is made again.
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.NoError(t, err)
	assert.Equal(t, []string{"hello", "hello"}, comments(t, s, tk.ID))
}

// The caller is told that a write may have landed, tries again later, from
// a daemon that has restarted since, and it is still made once.
func TestAWriteGivenBackUnansweredIsMadeOnceWhenTriedAgain(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	f := newFlaky(t, srv.URL())
	o := options(t, f.URL, srv.TokenFile("ada", "m1"))
	o.RetryFor = time.Nanosecond
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)

	change := &tickets.TicketChange{Comment: ptr("done")}
	f.lose.Store(2)
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.ErrorIs(t, err, tickets.ErrOutcomeUnknown)
	_, err = s.Update(t.Context(), user, tk.ID, change)
	require.ErrorIs(t, err, tickets.ErrOutcomeUnknown)

	s = open(t, o)
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.NoError(t, err)
	_, err = s.Update(t.Context(), user, tk.ID, change)
	require.NoError(t, err)
	assert.Equal(t, []string{"hello", "done"}, comments(t, s, tk.ID))
}

// A write that may have landed keeps its name when the server is then
// unreachable: the second failure says nothing of the first.
func TestAnUnansweredWriteKeepsItsNameThroughAnOutage(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	f := newFlaky(t, srv.URL())
	token := srv.TokenFile("ada", "m1")
	o := options(t, f.URL, token)
	o.RetryFor = time.Nanosecond
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	f.lose.Store(1)
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.ErrorIs(t, err, tickets.ErrOutcomeUnknown)

	require.NoError(t, os.Chmod(token, 0o644))
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	require.NoError(t, os.Chmod(token, 0o600))
	_, err = s.Comment(t.Context(), user, tk.ID, "hello")
	require.NoError(t, err)
	assert.Equal(t, []string{"hello"}, comments(t, s, tk.ID))
}

// A write never sent wasn't made: made later, it is a new one.
func TestAWriteNeverSentIsRefusedAndForgotten(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	o.RetryFor = time.Nanosecond
	names := &countingWrites{Writes: o.Writes}
	o.Writes = names
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	srv.Stop()
	// A new client has no idle connection to the server that just stopped,
	// so the write is refused before it can be sent (a reused one can fail
	// halfway through and truly be an unknown outcome).
	down := open(t, o)
	_, err = down.Comment(t.Context(), user, tk.ID, "hello")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	require.NotErrorIs(t, err, tickets.ErrOutcomeUnknown)
	assert.Zero(t, names.open.Load())
	srv.Start()
	assert.Empty(t, comments(t, open(t, o), tk.ID))
}

type countingWrites struct {
	Writes
	open atomic.Int32
}

func (c *countingWrites) Begin(ctx context.Context, fp string) (string, bool, error) {
	c.open.Add(1)
	return c.Writes.Begin(ctx, fp)
}

func (c *countingWrites) End(ctx context.Context, id string) error {
	c.open.Add(-1)
	return c.Writes.End(ctx, id)
}

// A server that takes the connection and never answers is found out.
func TestReadsFailFastWhileTheServerIsAway(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	f := newFlaky(t, srv.URL())
	o := options(t, f.URL, srv.TokenFile("ada", "m1"))
	fc := clock.NewFake(time.Now())
	o.Clock = fc
	s := open(t, o)
	_, err := s.List(t.Context(), &tickets.Query{})
	require.NoError(t, err)

	f.lose.Store(1)
	_, err = s.List(t.Context(), &tickets.Query{})
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	made := f.calls.Load()
	_, err = s.List(t.Context(), &tickets.Query{})
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	assert.Equal(t, made, f.calls.Load(), "it isn't asked again so soon")
	fc.Advance(restFor)
	_, err = s.List(t.Context(), &tickets.Query{})
	require.NoError(t, err)

	gone, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.List(gone, &tickets.Query{})
	require.Error(t, err)
	_, err = s.List(t.Context(), &tickets.Query{})
	require.NoError(t, err, "one caller giving up isn't the server being away")
}

func TestATokenThatIsntThisMachinesIsRefused(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	for name, who := range map[string][2]string{"machine": {"ada", "m2"}, "user": {"bob", "m1"}} {
		t.Run(name, func(t *testing.T) {
			o := options(t, srv.URL(), srv.TokenFile(who[0], who[1]))
			o.RetryFor = time.Nanosecond
			s := open(t, o)
			require.ErrorIs(t, s.Check(t.Context()), ErrWrongToken)
			_, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
			require.ErrorIs(t, err, ErrWrongToken)
			require.ErrorIs(t, err, tickets.ErrUnreachable, "nobody takes it for the ticket's own state")
			_, err = s.StoreOf(t.Context(), "1")
			require.ErrorIs(t, err, ErrWrongToken, "another's store id is never taken for this machine's")
		})
	}
	all := srv.Run("claim", "list")
	assert.NotContains(t, all, "t\n")
}

func TestARevokedTokenIsNoAnswerAboutTheTicket(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	o.RetryFor = time.Nanosecond
	s := open(t, o)
	require.NoError(t, s.Check(t.Context()))
	srv.Run("token", "revoke", "1")
	_, err := s.Get(t.Context(), "1")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
	require.NotErrorIs(t, err, tickets.ErrNotFound)
	_, err = s.Comment(t.Context(), user, "1", "x")
	require.ErrorIs(t, err, tickets.ErrUnreachable)
}

func TestTheTokenFileIsTheUsersAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		require.NoError(t, os.Chmod(path, mode))
		return path
	}
	got, err := readToken(write("good", "s3cret\n", 0o600))
	require.NoError(t, err)
	assert.Equal(t, "s3cret", string(got))
	assert.NotContains(t, fmt.Sprintf("%s %v %+v %#v %q", got, got, got, got, got), "s3cret")
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "token", got)
	assert.NotContains(t, log.String(), "s3cret")

	fifo := filepath.Join(dir, "fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	for name, path := range map[string]string{
		"group":   write("group", "s3cret", 0o640),
		"others":  write("others", "s3cret", 0o604),
		"empty":   write("empty", "\n", 0o600),
		"two":     write("two", "s3cret more", 0o600),
		"long":    write("long", strings.Repeat("s3cret", maxToken), 0o600),
		"fifo":    fifo,
		"dir":     dir,
		"missing": filepath.Join(dir, "missing"),
	} {
		_, err := readToken(path)
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), "s3cret", name)
	}
}

func TestTheAddressIsChecked(t *testing.T) {
	t.Parallel()
	_, err := Open(options(t, "tickets", "t"))
	require.ErrorContains(t, err, "ticketing.url")
	o := options(t, "http://192.0.2.1:7420", filepath.Join(t.TempDir(), "t"))
	require.NoError(t, os.WriteFile(o.TokenFile, []byte("s3cret"), 0o600))
	require.ErrorIs(t, open(t, o).Check(t.Context()), tickets.ErrUnreachable)
}

// next is the feed's next event.
func next(t *testing.T, s *System) tickets.TicketEvent {
	t.Helper()
	ctx := testwait.Step(t, "the feed's next event")
	select {
	case ev := <-s.Events():
		return ev
	case <-ctx.Done():
		require.FailNow(t, ctx.Err().Error(), "the feed's health: %v", s.Health().Err)
		return tickets.TicketEvent{}
	}
}

func TestTheFeedStartsWithTheServerAway(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	tk, err := open(t, o).Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	srv.Stop()
	fc := clock.NewFake(time.Now())
	o.Clock = fc
	s := open(t, o)
	require.NoError(t, s.Start(t.Context(), ""))
	h := s.Health()
	require.ErrorIs(t, h.Err, tickets.ErrUnreachable)
	assert.False(t, h.Since.IsZero())
	require.ErrorIs(t, s.Start(t.Context(), ""), tickets.ErrAlreadyStarted, "it is starting by itself")
	fc.BlockUntil(1)
	fc.Advance(feedRetry)
	fc.BlockUntil(1)
	assert.Equal(t, h.Since, s.Health().Since, "the same outage")
	srv.Start()
	fc.Advance(feedRetry)
	assert.Equal(t, tk.ID, next(t, s).Ticket)
	// The feed marks itself healthy just after its first event can be read.
	testwait.Until(t, "the feed to report itself healthy", func() bool { return s.Health().Healthy() })
}

// A cursor the server doesn't know, given while it was away, doesn't keep
// the feed from starting when it is back.
func TestAnUnknownCursorReplaysWhenTheServerIsBack(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	tk, err := open(t, o).Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	require.ErrorIs(t, open(t, o).Start(t.Context(), "nonsense"), tickets.ErrInvalidCursor)

	srv.Stop()
	fc := clock.NewFake(time.Now())
	o.Clock = fc
	s := open(t, o)
	require.NoError(t, s.Start(t.Context(), "nonsense"))
	srv.Start()
	fc.BlockUntil(1)
	fc.Advance(feedRetry)
	assert.Equal(t, tk.ID, next(t, s).Ticket)
}

func TestStopEndsAFeedThatNeverStarted(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := l.Addr().String()
	require.NoError(t, l.Close())
	o := options(t, "http://"+address, filepath.Join(t.TempDir(), "missing"))
	s := open(t, o)
	require.NoError(t, s.Start(t.Context(), ""))
	require.NoError(t, s.Close())
	_, more := <-s.Events()
	assert.False(t, more, "the channel is closed, as any stopped feed's is")
}

func TestClassifyKeepsTheServersJudgement(t *testing.T) {
	t.Parallel()
	require.NoError(t, classify(nil, true))
	for _, err := range []error{tickets.ErrNotFound, tickets.ErrClaimed, tickets.ErrNotOnMachine, io.EOF} {
		assert.Equal(t, err, classify(err, true))
		assert.False(t, errors.Is(classify(err, false), tickets.ErrUnreachable))
	}
}

// An outage that goes on past a retry is the same outage, since its start,
// with the trouble it has now.
func TestTheFeedGoesOnTryingThroughALongOutage(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	tk, err := open(t, o).Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	srv.Stop()
	fc := clock.NewFake(time.Now())
	o.Clock = fc
	s := open(t, o)
	require.NoError(t, s.Start(t.Context(), ""))
	since := s.Health().Since
	require.NotErrorIs(t, s.Health().Err, ErrTokenFile)
	require.NoError(t, os.Chmod(o.TokenFile, 0o644))
	fc.BlockUntil(1)
	fc.Advance(feedRetry)
	// Waiting again, it has reported the try before.
	fc.BlockUntil(1)
	h := s.Health()
	require.ErrorIs(t, h.Err, ErrTokenFile)
	assert.Equal(t, since, h.Since)

	require.NoError(t, os.Chmod(o.TokenFile, 0o600))
	srv.Start()
	fc.Advance(feedRetry)
	ev := next(t, s)
	assert.Equal(t, tk.ID, ev.Ticket)
	assert.NoError(t, s.Handled(t.Context(), ev.Cursor))
}

// A write that may have landed is still said to when what follows it was
// never sent, and the caller gives up between two tries.
func TestAWriteGivenUpBetweenTriesMayHaveLanded(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	f := newFlaky(t, srv.URL())
	token := srv.TokenFile("ada", "m1")
	o := options(t, f.URL, token)
	fc := clock.NewFake(time.Now())
	o.Clock = fc
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)

	f.lose.Store(1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.Comment(ctx, user, tk.ID, "hello")
		done <- err
	}()
	fc.BlockUntil(1)
	require.NoError(t, os.Chmod(token, 0o644)) // refused before it is sent
	fc.Advance(retryFirst)
	fc.BlockUntil(1)
	cancel()
	require.ErrorIs(t, <-done, tickets.ErrOutcomeUnknown)

	require.NoError(t, os.Chmod(token, 0o600))
	assert.Equal(t, []string{"hello"}, comments(t, s, tk.ID))
}

// brokenWrites can't record a write, or that it was answered.
type brokenWrites struct {
	Writes
	begin, end error
}

func (b *brokenWrites) Begin(ctx context.Context, fp string) (string, bool, error) {
	if b.begin != nil {
		return "", false, b.begin
	}
	return b.Writes.Begin(ctx, fp)
}

func (b *brokenWrites) End(ctx context.Context, id string) error {
	if b.end != nil {
		return b.end
	}
	return b.Writes.End(ctx, id)
}

func TestAWriteThatCantBeRecordedIsntMade(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	names := &brokenWrites{Writes: o.Writes}
	o.Writes = names
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	names.begin = io.ErrShortWrite
	_, err = s.Comment(t.Context(), user, tk.ID, "unrecorded")
	require.ErrorIs(t, err, io.ErrShortWrite)

	names.begin, names.end = nil, io.ErrShortWrite
	_, err = s.Comment(t.Context(), user, tk.ID, "answered")
	require.NoError(t, err, "it is made, whatever becomes of its record")
	assert.Equal(t, []string{"answered"}, comments(t, s, tk.ID))
}

func TestAWriteTheCallerNamedIsMadeOnceUnderThatName(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	o := options(t, srv.URL(), srv.TokenFile("ada", "m1"))
	names := &brokenWrites{Writes: o.Writes}
	o.Writes = names
	s := open(t, o)
	tk, err := s.Create(t.Context(), user, &tickets.NewTicket{Title: "t"})
	require.NoError(t, err)
	names.begin = io.ErrShortWrite // it isn't asked for another name
	ctx := tickets.WithRequestID(t.Context(), "0123456789abcdef")
	for range 2 {
		_, err = s.Comment(ctx, user, tk.ID, "hello")
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"hello"}, comments(t, s, tk.ID))
}

func ptr[T any](v T) *T { return &v }

// Only this machine's own progress can be recorded: the server takes the
// machine from the token, so another's name would be passed over in silence.
func TestProgressIsOnlyRecordedAsThisMachine(t *testing.T) {
	t.Parallel()
	srv := ticketservertest.New(t)
	s := open(t, options(t, srv.URL(), srv.TokenFile("ada", "m1")))
	for name, tc := range map[string]struct {
		machine ident.MachineID
		want    error
	}{"no machine": {"", tickets.ErrInvalid}, "another machine": {"m2", ErrWrongToken}} {
		t.Run(name, func(t *testing.T) {
			_, err := s.RecordWorkflowProgress(t.Context(), user, "1", tc.machine, &tickets.WorkflowProgress{DeliveredMessageID: 1})
			require.ErrorIs(t, err, tc.want)
		})
	}
}
