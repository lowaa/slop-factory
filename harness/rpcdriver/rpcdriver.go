// Package rpcdriver is the shared kit behind every programmatic harness
// driver (claude-code/stream-json, codex/app-server, pi/rpc): it runs the
// process through agentproc, reads its stdout as newline-delimited messages,
// and maps the harness's own protocol, through a per-harness Codec, onto
// harness.Conversation.
//
// The kit owns the Conversation contract, so a codec needn't: it brackets
// the turns a codec reports, queues the events and the writes so nothing
// waits on the consumer or on the harness reading, keeps and resends the
// messages a harness can't take yet (hold.go), refuses Send and Interrupt
// once a Stop has begun, and checks the protocol for drift.
package rpcdriver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/versions"
)

// Codec is one harness's protocol.
type Codec interface {
	// Open runs the handshake, after the process starts and before anything
	// is sent. It returns the conversation's id. Lines the handshake waits
	// for arrive through Decode; Open may block on them via the next channel.
	Open(ctx context.Context, w *Wire, next func(context.Context) ([]byte, error)) (string, error)
	// Send encodes a user message. midTurn says a turn is running, for
	// protocols that steer differently from starting a turn. A message the
	// harness can't take yet is handed back with Wire.Hold, and comes
	// through Send again when it can.
	Send(ctx context.Context, w *Wire, msg *harness.Message, midTurn bool) error
	// Interrupt asks the harness to stop the running turn.
	Interrupt(ctx context.Context, w *Wire) error
	// Decode turns one stdout line into events. It may write replies (an
	// approval, a ping) through w, and report the harness's version and
	// lines it doesn't know (Wire.HarnessVersion, Wire.Unknown). It reports
	// the harness's turn starts and ends as they come: the kit drops a
	// start inside a turn and an end outside one. A line's events are
	// applied as one step, so an end and the next turn's start from one
	// line never show the session settled.
	Decode(line []byte, w *Wire) ([]harness.Event, error)
}

// ErrFatal ends the session, when an error from Decode or Oversized wraps it,
// or a codec raises it with Wire.FatalStep: the harness did something the
// codec can't let it go on from. It is killed, nothing it says after is
// reported, and Exited carries the error. Any other error is a line the codec
// couldn't read, which is only counted.
var ErrFatal = errors.New("rpcdriver: the session can't go on")

// Oversizer is a codec that can make something of a line too long to read
// whole: it is given the line's first bytes, which PrefixObject reads, so
// that a turn end carrying a huge result still ends the turn.
type Oversizer interface {
	Oversized(prefix []byte, w *Wire) ([]harness.Event, error)
}

// TurnForgetter is a codec with turn state of its own, reset when the
// consumer has the kit forget a turn (Conversation.ForgetTurn). It is
// called between lines, never during a Decode.
type TurnForgetter interface {
	ForgetTurn()
}

// Unanswered is a codec whose Send records a message until the harness
// answers it (pi's response). Messages still unanswered when the session
// exits are Undelivered, so the caller sends them again.
type Unanswered interface {
	Unanswered() []*harness.Message
}

// DefaultKillGrace is Options.KillGrace's default.
const DefaultKillGrace = 5 * time.Second

// Options configure one conversation.
type Options struct {
	Harness, Driver string
	Codec           Codec
	Spec            *harness.LaunchSpec
	Logger          *slog.Logger
	Clock           clock.Clock
	// KillGrace is how long a SIGTERM gets before SIGKILL; zero means
	// DefaultKillGrace.
	KillGrace time.Duration
	// Attach is the hand-over plan's TUI command, given the conversation id.
	Attach func(id string) *harness.LaunchSpec
	// Tested is the harness's tested range, which the version its codec
	// reports is checked against; the zero Range checks nothing.
	Tested versions.Range
	// MaxLine bounds one stdout line; zero is 32MiB.
	MaxLine int
	// Launch starts the harness's process; nil runs Spec as a child
	// (agentproc). Tests give an in-process stand-in, so the driver under
	// them is this one, not a re-implementation of its contract.
	Launch Launcher
}
