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
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// timeout bounds each wait, so a broken test fails rather than hangs.
const timeout = 30 * time.Second

// relay copies its stdin to the fifo $1 and the fifo $2 to its stdout. The
// background cat reads stdin through a copy, as sh gives a background
// command /dev/null for its own; it exits when the conversation closes
// stdin, and the process when the test closes $2 (Peer.Exit).
const relay = `exec 3<&0; cat <&3 >"$1" 2>/dev/null & exec cat <"$2" 3<&-`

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
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	type started struct {
		c   *rpcdriver.Conversation
		err error
	}
	done := make(chan started, 1)
	go func() {
		c, err := rpcdriver.Start(ctx, o)
		done <- started{c, err}
	}()
	p := openPeer(ctx, t, in, out)
	if handshake != nil {
		handshake(p)
	}
	var s started
	select {
	case s = <-done:
	case <-ctx.Done():
		require.FailNow(t, "the handshake never finished")
	}
	require.NoError(t, s.err)
	t.Cleanup(func() {
		_ = s.c.Stop(context.Background(), true)
		p.Exit()
	})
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

// openPeer opens the test's ends of the fifos; each open waits for the
// relay's end.
func openPeer(ctx context.Context, t *testing.T, in, out string) *Peer {
	t.Helper()
	r, err := os.OpenFile(in, os.O_RDONLY, 0) // #nosec G304 -- the test's own fifo
	require.NoError(t, err)
	w, err := os.OpenFile(out, os.O_WRONLY, 0) // #nosec G304 -- the test's own fifo
	require.NoError(t, err)
	p := &Peer{t: t, ctx: ctx, lines: make(chan []byte, 64), out: w}
	go p.read(r)
	return p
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
	select {
	case line, ok := <-p.lines:
		require.True(p.t, ok, "the harness's input closed")
		return line
	case <-p.ctx.Done():
		require.FailNow(p.t, "the codec wrote nothing")
	}
	return nil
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

// NewEvents reads conv's events, waiting at most the kit's timeout for each.
func NewEvents(t *testing.T, conv harness.Conversation) *Events {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return &Events{t: t, ctx: ctx, conv: conv}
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
