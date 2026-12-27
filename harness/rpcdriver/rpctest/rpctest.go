// Package rpctest runs a codec inside a real rpcdriver.Conversation, with
// the test playing the harness: a relay process passes the codec's writes
// to the test and the test's lines back as the harness's stdout, so a test
// drives the conversation through harness.Conversation, line by line,
// without a real harness or a timing guess.
package rpctest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/testfifo"
	"github.com/lowaa/slop-factory/harness/testwait"
)

// relay copies its stdin to the fifo $1 and the fifo $2 to its stdout. The
// background cat reads stdin through a copy, as sh gives a background
// command /dev/null for its own; it exits when the conversation closes
// stdin, and the process when the test closes $2 (Peer.Exit). It opens $1
// before $2, which openFIFOs counts on. It closes its copies in an exec of
// their own: macOS's sh, a bash 3.2, leaves a command it execs a saved copy
// of each one closed for it, and $1 would never end.
const relay = `exec 3<&0 4>"$1"; cat <&3 >&4 2>/dev/null & exec 3<&- 4>&-; exec cat <"$2"`

// Peer is the harness's side of the conversation.
type Peer struct {
	t   *testing.T
	ctx context.Context
	// lines are what the codec wrote; closed when it closes the harness's
	// input.
	lines chan []byte
	out   *os.File
}

// Start runs opts' codec against a Peer. handshake plays the harness's
// side of the codec's Open, as Start won't return until it is done.
// Options left zero get a discarding logger, the real clock and a short
// kill grace.
func Start(t *testing.T, opts *rpcdriver.Options, handshake func(*Peer)) (*rpcdriver.Conversation, *Peer) {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	require.NoError(t, syscall.Mkfifo(in, 0o600))
	require.NoError(t, syscall.Mkfifo(out, 0o600))
	o := relayed(t, opts, dir, in, out)
	ctx, cancel := context.WithCancel(testwait.Context(t, "the conversation to start, and what its peer does"))
	var p *Peer
	s := &started{done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.c, s.err = rpcdriver.Start(ctx, o)
	}()
	// However far the start gets: a test that fails before it is done leaves
	// no conversation behind either.
	t.Cleanup(func() {
		cancel()
		<-s.done
		if s.c != nil {
			_ = s.c.Stop(context.Background(), true)
		}
		if p != nil {
			p.Exit()
		}
	})
	r, w, err := openFIFOs(ctx, s, in, out)
	require.NoError(t, err)
	p = &Peer{t: t, ctx: ctx, lines: make(chan []byte, 64), out: w}
	go p.read(r)
	if handshake != nil {
		handshake(p)
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		require.FailNow(t, "the handshake never finished")
	}
	require.NoError(t, s.err)
	return s.c, p
}

// relayed is opts running the relay between the fifos in and out, with
// its zero options defaulted.
func relayed(t *testing.T, opts *rpcdriver.Options, dir, in, out string) *rpcdriver.Options {
	t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(t, err)
	o := *opts
	o.Spec = &harness.LaunchSpec{Path: sh, Args: []string{"-c", relay, "relay", in, out}, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: dir}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	if o.KillGrace == 0 {
		o.KillGrace = time.Millisecond
	}
	if o.Harness == "" {
		o.Harness, o.Driver = "test", "test"
	}
	return &o
}

// started is a conversation's start under way: c and err are its outcome,
// once done is closed.
type started struct {
	done chan struct{}
	c    *rpcdriver.Conversation
	err  error
}

// openFIFOs opens the test's ends of the fifos, once the relay has its own:
// until ctx ends, or the start fails, after which no relay will come. It
// never sleeps in an open, which can't be cancelled, and which on macOS can
// miss the relay's (testfifo).
func openFIFOs(ctx context.Context, s *started, in, out string) (r, w *os.File, err error) {
	// Both ends at once, which never waits, and lets no other open of in wait.
	hold, err := os.OpenFile(in, os.O_RDWR, 0) // #nosec G304 -- the test's own fifo
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = hold.Close() }()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		select {
		case <-s.done:
			// A start that went well may be ahead of its relay's opens.
			if s.err != nil {
				cancel(s.err)
			}
		case <-ctx.Done():
		}
	}()
	if w, err = testfifo.AwaitReader(ctx, out); err != nil {
		if why := context.Cause(ctx); why != nil {
			err = fmt.Errorf("rpctest: the relay never opened its fifos: %w", why)
		}
		return nil, nil, err
	}
	// The relay opened in first, so without the hold in now ends when the
	// relay closes it.
	if r, err = os.Open(in); err != nil { // #nosec G304 -- the test's own fifo
		_ = w.Close()
		return nil, nil, err
	}
	return r, w, nil
}

func (p *Peer) read(r *os.File) {
	defer close(p.lines)
	defer func() { _ = r.Close() }()
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		p.lines <- append([]byte(nil), sc.Bytes()...)
	}
}

// Recv is the next line the codec wrote.
func (p *Peer) Recv() []byte {
	p.t.Helper()
	var line []byte
	var ok bool
	select {
	case line, ok = <-p.lines:
		require.True(p.t, ok, "the harness's input closed")
	case <-p.ctx.Done():
		require.FailNow(p.t, "the codec wrote nothing")
	}
	return line
}

// RecvJSON decodes the next line the codec wrote into v.
func (p *Peer) RecvJSON(v any) {
	p.t.Helper()
	require.NoError(p.t, json.Unmarshal(p.Recv(), v))
}

// Closed waits for the conversation to close the harness's input, as a
// graceful Stop does, having read nothing more.
func (p *Peer) Closed() {
	p.t.Helper()
	select {
	case line, ok := <-p.lines:
		require.False(p.t, ok, "the codec wrote %s", line)
	case <-p.ctx.Done():
		require.FailNow(p.t, "the harness's input was never closed")
	}
}

// Write writes lines as the harness's output.
func (p *Peer) Write(lines ...string) {
	p.t.Helper()
	for _, l := range lines {
		_, err := p.out.WriteString(l + "\n")
		require.NoError(p.t, err)
	}
}

// Exit ends the harness: its stdout closes, and the relay exits.
func (p *Peer) Exit() { _ = p.out.Close() }

// Events reads a conversation's events for a test.
type Events struct {
	t    *testing.T
	ctx  context.Context
	conv harness.Conversation
}

// NewEvents reads conv's events, all within one testwait limit.
func NewEvents(t *testing.T, conv harness.Conversation) *Events {
	return &Events{t: t, ctx: testwait.Context(t, "the conversation's events"), conv: conv}
}

// Next is the next event of one of kinds, skipping the others.
func (e *Events) Next(kinds ...harness.EventKind) harness.Event {
	e.t.Helper()
	for {
		select {
		case ev, ok := <-e.conv.Events():
			require.True(e.t, ok, "events closed waiting for %v", kinds)
			for _, k := range kinds {
				if ev.Kind == k {
					return ev
				}
			}
		case <-e.ctx.Done():
			require.FailNow(e.t, "timed out waiting for an event", "%v", kinds)
		}
	}
}

// Drain reads to the end, the Exited event, and returns the events of
// kinds on the way.
func (e *Events) Drain(kinds ...harness.EventKind) []harness.Event {
	e.t.Helper()
	var out []harness.Event
	for {
		select {
		case ev, ok := <-e.conv.Events():
			if !ok {
				return out
			}
			for _, k := range kinds {
				if ev.Kind == k {
					out = append(out, ev)
				}
			}
		case <-e.ctx.Done():
			require.FailNow(e.t, "timed out waiting for the events to close")
		}
	}
}
