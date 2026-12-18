package rpcdriver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/adapter"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMain(m *testing.M) {
	rpchosttest.ExecIfWrapper()
	os.Exit(m.Run())
}

const (
	agent   = ident.AgentID("t1-a")
	timeout = 30 * time.Second
)

// countingCodec numbers the lines it decodes, so a line decoded twice, or
// skipped, or a count not carried across daemons, shows in the text. The
// line "turn" starts a turn and "end" ends it; any other is Text.
type countingCodec struct{ n int }

func (c *countingCodec) Open(ctx context.Context, _ *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
	_, err := next(ctx) // "ready"
	return "conv-1", err
}

func (c *countingCodec) Send(_ context.Context, w *rpcdriver.Wire, msg *harness.Message, _ bool) error {
	return w.WriteMessage([]byte(msg.Text), msg)
}

func (c *countingCodec) Interrupt(context.Context, *rpcdriver.Wire) error { return nil }

func (c *countingCodec) Decode(line []byte, _ *rpcdriver.Wire) ([]harness.Event, error) {
	c.n++
	switch string(line) {
	case "turn":
		return []harness.Event{{Kind: harness.TurnStarted}}, nil
	case "end":
		return []harness.Event{{Kind: harness.TurnEnded, Outcome: harness.TurnCompleted}}, nil
	}
	return []harness.Event{{Kind: harness.Text, Text: fmt.Sprintf("%d:%s", c.n, line)}}, nil
}

func (c *countingCodec) Snapshot() (json.RawMessage, error) { return json.Marshal(c.n) }

func (c *countingCodec) Restore(state json.RawMessage) ([]harness.Event, error) {
	return nil, json.Unmarshal(state, &c.n)
}

// script is the harness: it echoes what it is told to say, and can be
// told to write half a line, or to wait, until the test's go file
// exists, before going on: what it writes then is written while no daemon
// reads.
const script = `
await() { while [ ! -e "$GO" ]; do sleep 0.01; done; }
echo ready
while read -r cmd arg; do
	case $cmd in
	say) echo "$arg" ;;
	half) printf %s "$arg"; : >"$MARK"; await; echo; echo away ;;
	exitaway) await; echo bye; exit "$arg" ;;
	esac
done`

// rig is a hosted session of the script, and what the test needs to take
// it up again.
type rig struct {
	t         *testing.T
	base      *adapter.Base
	mark, go_ string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	h, _ := rpchosttest.Host(t, &rpchosttest.Options{})
	dir := t.TempDir()
	return &rig{t: t, base: &adapter.Base{RPC: h}, mark: filepath.Join(dir, "mark"), go_: filepath.Join(dir, "go")}
}

func (r *rig) options() *rpcdriver.Options {
	return &rpcdriver.Options{
		Harness: "test", Driver: "test", Codec: &countingCodec{},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Second,
	}
}

func (r *rig) start() *rpcdriver.Conversation {
	r.t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(r.t, err)
	o := r.options()
	o.Spec = &harness.LaunchSpec{
		Path: sh, Args: []string{"-c", script}, Dir: r.t.TempDir(),
		Env: []string{"PATH=" + os.Getenv("PATH"), "MARK=" + r.mark, "GO=" + r.go_},
	}
	o.Launch = r.base.Launcher(agent)
	o.Attach = func(id string) *harness.LaunchSpec { return &harness.LaunchSpec{Path: "attach", Args: []string{id}} }
	c, err := rpcdriver.Start(ctx(r.t), o)
	require.NoError(r.t, err)
	r.t.Cleanup(func() { _ = c.Stop(context.Background(), true) })
	return c
}

func (r *rig) adopt() *rpcdriver.Conversation {
	r.t.Helper()
	conv, err := r.base.AdoptRPC(ctx(r.t), agent, r.options())
	require.NoError(r.t, err)
	r.t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	return conv.(*rpcdriver.Conversation)
}

// release lets the script go on past await.
func (r *rig) release() { require.NoError(r.t, os.WriteFile(r.go_, nil, 0o600)) }

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return c
}

// next is the next event, failing the test at the end of the stream.
func next(t *testing.T, c harness.Conversation) harness.Event {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		require.True(t, ok, "the events ended")
		return ev
	case <-time.After(timeout):
		require.FailNow(t, "no event")
	}
	return harness.Event{}
}

func say(t *testing.T, c harness.Conversation, text string) {
	t.Helper()
	require.NoError(t, c.Send(ctx(t), &harness.Message{Text: text}))
}

// summary is what an event shows of itself here.
func summary(ev harness.Event) string {
	if ev.Kind == harness.Text {
		return ev.Text
	}
	return kindNames[ev.Kind]
}

var kindNames = map[harness.EventKind]string{
	harness.Ready: "ready", harness.TurnStarted: "turn started", harness.TurnEnded: "turn ended", harness.Exited: "exited",
}

func nextIs(t *testing.T, c harness.Conversation, want string) {
	t.Helper()
	assert.Equal(t, want, summary(next(t, c)))
}

// rest is what is left of the stream, to its close.
func rest(t *testing.T, c harness.Conversation) []string {
	t.Helper()
	var out []string
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				return out
			}
			out = append(out, summary(ev))
		case <-time.After(timeout):
			require.FailNow(t, "the events never ended")
		}
	}
}

// A session let go of mid-turn, mid-line, is taken up by the next daemon
// where it was left: every line is decoded once, the codec's state
// carries on, the half line written before the let-go is read whole, and
// what the harness wrote meanwhile isn't lost.
func TestALetGoSessionIsTakenUpWhereItWasLeft(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.start()
	nextIs(t, c, "ready")
	say(t, c, "say turn")
	nextIs(t, c, "turn started")
	say(t, c, "say a")
	nextIs(t, c, "2:a")
	say(t, c, "half b")
	require.Eventually(t, func() bool { _, err := os.Stat(r.mark); return err == nil }, timeout, 5*time.Millisecond,
		"the harness wrote half a line")

	require.NoError(t, c.Close())
	assert.Empty(t, rest(t, c), "the events end with no exit")
	assert.ErrorIs(t, c.Send(ctx(t), &harness.Message{Text: "say late"}), harness.ErrExited)
	assert.NoError(t, c.Stop(ctx(t), true), "a stop after the let-go leaves the session be")
	r.release()

	d := r.adopt()
	assert.Equal(t, "conv-1", d.Ref().ID)
	nextIs(t, d, "ready")
	nextIs(t, d, "turn started")
	nextIs(t, d, "3:b")
	nextIs(t, d, "4:away")
	say(t, d, "say e")
	nextIs(t, d, "5:e")
	say(t, d, "say end")
	nextIs(t, d, "turn ended")
	plan, err := d.AttachPlan(ctx(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"conv-1"}, plan.Command.Args, "the hand-over carried over")
	require.NoError(t, d.Stop(ctx(t), false))
	assert.Equal(t, []string{"exited"}, rest(t, d))
}

// A harness that exits while no daemon reads is taken up to its end: what
// it wrote, then its exit.
func TestASessionThatExitedWhileAwayIsTakenUpToItsExit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.start()
	nextIs(t, c, "ready")
	say(t, c, "exitaway 3")
	require.NoError(t, c.Close())
	rest(t, c)
	r.release()

	d := r.adopt()
	nextIs(t, d, "ready")
	nextIs(t, d, "turn started") // the Send opened one
	nextIs(t, d, "1:bye")
	ev := next(t, d)
	assert.Equal(t, harness.Exited, ev.Kind)
	assert.Equal(t, 3, ev.ExitCode)
}

// A session can be let go of only while it runs as it was: not once a
// stop has begun, nor twice.
func TestCloseRefusesASessionStopping(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.start()
	nextIs(t, c, "ready")
	require.NoError(t, c.Stop(ctx(t), false))
	assert.Error(t, c.Close())
	_, err := r.base.AdoptRPC(ctx(t), agent, r.options())
	assert.ErrorIs(t, err, harness.ErrNoSession)

	c = r.start()
	nextIs(t, c, "ready")
	require.NoError(t, c.Close())
	assert.Error(t, c.Close())
}
