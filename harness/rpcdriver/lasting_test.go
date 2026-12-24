package rpcdriver_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/adapter"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/rpcdriver"
	"github.com/lowaa/slop-factory/harness/rpchost"
	"github.com/lowaa/slop-factory/harness/rpchost/rpchosttest"
	"github.com/lowaa/slop-factory/harness/sessionhost"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMain(m *testing.M) {
	rpchosttest.ExecIfWrapper()
	os.Exit(m.Run())
}

const agent = ident.AgentID("t1-a")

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
	deaf) echo deaf; exec sleep 1000 ;;
	esac
done`

// rig is a hosted session of the script, and what the test needs to take
// it up again.
type rig struct {
	t         *testing.T
	base      *adapter.Base
	tmux      *sessionhost.Tmux
	mark, go_ string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	h, tmux := rpchosttest.Host(t, &rpchosttest.Options{})
	dir := t.TempDir()
	return &rig{t: t, tmux: tmux, base: &adapter.Base{RPC: h, Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}}, mark: filepath.Join(dir, "mark"), go_: filepath.Join(dir, "go")}
}

func (r *rig) options() *rpcdriver.Options {
	return &rpcdriver.Options{
		Harness: "test", Driver: "test", Codec: &countingCodec{},
		Logger: slog.New(slog.DiscardHandler), Clock: clock.Real{}, KillGrace: time.Second,
	}
}

func (r *rig) start() *rpcdriver.Conversation {
	r.t.Helper()
	return r.startWith(r.options())
}

// startWith starts the script with o, but for its process.
func (r *rig) startWith(o *rpcdriver.Options) *rpcdriver.Conversation {
	r.t.Helper()
	sh, err := exec.LookPath("sh")
	require.NoError(r.t, err)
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

// adopt takes the session up as a harness's Features.Adopt would.
func (r *rig) adopt() *rpcdriver.Conversation {
	r.t.Helper()
	adopt := adapter.Adopter(r.base, &registry.Descriptor{Name: "test"}, "test", func() *countingCodec { return &countingCodec{} })
	require.NotNil(r.t, adopt)
	conv, err := adopt(ctx(r.t), agent, "")
	require.NoError(r.t, err)
	r.t.Cleanup(func() { _ = conv.Stop(context.Background(), true) })
	return conv.(*rpcdriver.Conversation)
}

// release lets the script go on past await.
func (r *rig) release() { require.NoError(r.t, os.WriteFile(r.go_, nil, 0o600)) }

func ctx(t *testing.T) context.Context {
	return testwait.Step(t, "the conversation's step")
}

// next is the next event, failing the test at the end of the stream.
func next(t *testing.T, c harness.Conversation) harness.Event {
	t.Helper()
	ev, ok := testwait.Recv(t, "an event", c.Events())
	require.True(t, ok, "the events ended")
	return ev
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
		ev, ok := testwait.Recv(t, "the events to end", c.Events())
		if !ok {
			return out
		}
		out = append(out, summary(ev))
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
	testwait.Until(t, "the harness to write half a line", func() bool { _, err := os.Stat(r.mark); return err == nil })

	require.NoError(t, c.Close())
	assert.Empty(t, rest(t, c), "the events end with no exit")
	assert.ErrorIs(t, c.Send(ctx(t), &harness.Message{Text: "say late"}), harness.ErrExited)
	assert.NoError(t, c.Stop(ctx(t), true), "a stop after the let-go leaves the session be")
	r.release()

	d := r.adopt()
	assert.Equal(t, "conv-1", d.Ref().ID)
	assert.Empty(t, d.PendingPermissions(), "a codec that asks nothing has nothing pending")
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

// brokenCodec can't carry its state across: its Snapshot or its Restore
// fails.
type brokenCodec struct {
	countingCodec
	snapshot, restore bool
}

func (c *brokenCodec) Snapshot() (json.RawMessage, error) {
	if c.snapshot {
		return nil, errors.New("no snapshot")
	}
	return c.countingCodec.Snapshot()
}

func (c *brokenCodec) Restore(state json.RawMessage) ([]harness.Event, error) {
	if c.restore {
		return nil, errors.New("no restore")
	}
	return c.countingCodec.Restore(state)
}

// A session whose state can't be carried isn't let go of: it runs on as
// it was, for the caller to stop.
func TestCloseLeavesASessionItCantCarryRunning(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.options()
	o.Codec = &brokenCodec{snapshot: true}
	c := r.startWith(o)
	nextIs(t, c, "ready")
	assert.ErrorContains(t, c.Close(), "no snapshot")
	say(t, c, "say on")
	nextIs(t, c, "1:on")
}

// A session left with state its codec can't restore is ended rather than
// taken up, so the agent is resumed by id instead.
func TestASessionThatCantBeRestoredIsEnded(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.start()
	nextIs(t, c, "ready")
	require.NoError(t, c.Close())
	rest(t, c)

	o := r.options()
	o.Codec = &brokenCodec{restore: true}
	_, err := r.base.AdoptRPC(ctx(t), agent, o)
	require.ErrorIs(t, err, harness.ErrNoSession)
	assert.ErrorContains(t, err, "no restore")
	names, err := r.tmux.List(ctx(t))
	require.NoError(t, err)
	assert.NotContains(t, names, rpchost.Session(agent), "the session is ended")
	_, err = r.base.AdoptRPC(ctx(t), agent, r.options())
	assert.ErrorIs(t, err, harness.ErrNoSession, "the session is gone")
}

// A harness whose sessions aren't hosted can't have them taken up.
func TestAnUnhostedHarnessAdoptsNothing(t *testing.T) {
	t.Parallel()
	unhosted := &adapter.Base{}
	assert.Nil(t, adapter.Adopter(unhosted, &registry.Descriptor{Name: "test"}, "test", func() *countingCodec { return nil }))
	_, err := unhosted.AdoptRPC(ctx(t), agent, &rpcdriver.Options{})
	assert.ErrorIs(t, err, harness.ErrNoSession)
	assert.False(t, unhosted.SteeringCapabilities().OutlivesDaemon)
	assert.True(t, (&adapter.Base{RPC: newRig(t).base.RPC}).SteeringCapabilities().OutlivesDaemon)
}

// askingCodec is countingCodec with permission requests: the line "ask"
// asks one, an answer tells the harness to say so, and what is pending
// is carried across.
type askingCodec struct {
	countingCodec
	pending []string
}

func (c *askingCodec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	if string(line) != "ask" {
		return c.countingCodec.Decode(line, w)
	}
	c.pending = append(c.pending, "p1")
	return []harness.Event{{Kind: harness.PermissionAsked, Permission: &harness.PermissionRequest{ID: "p1"}}}, nil
}

func (c *askingCodec) Answer(w *rpcdriver.Wire, a *harness.PermissionAnswer) ([]harness.Event, error) {
	if len(c.pending) == 0 || c.pending[0] != a.ID {
		return nil, harness.ErrNoRequest
	}
	c.pending = nil
	return []harness.Event{{Kind: harness.PermissionClosed, Permission: &harness.PermissionRequest{ID: a.ID}}},
		w.WriteLine([]byte("say answered"))
}

func (c *askingCodec) DenyAll(*rpcdriver.Wire, string) []harness.Event { return nil }

func (c *askingCodec) Pending() []string { return c.pending }

func (c *askingCodec) Snapshot() (json.RawMessage, error) { return json.Marshal(c.pending) }

func (c *askingCodec) Restore(state json.RawMessage) ([]harness.Event, error) {
	if err := json.Unmarshal(state, &c.pending); err != nil {
		return nil, err
	}
	var evs []harness.Event
	for _, id := range c.pending {
		evs = append(evs, harness.Event{Kind: harness.PermissionAsked, Permission: &harness.PermissionRequest{ID: id}})
	}
	return evs, nil
}

// A permission request pending at a let-go is the next daemon's to
// answer: the old conversation can't, and the new one is asked again.
func TestAPermissionRequestPendingAtALetGoIsTheNextDaemons(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.options()
	o.Codec = &askingCodec{}
	c := r.startWith(o)
	nextIs(t, c, "ready")
	say(t, c, "say ask")
	ev := next(t, c)
	require.Equal(t, harness.PermissionAsked, ev.Kind)
	assert.Equal(t, []string{"p1"}, c.PendingPermissions())

	require.NoError(t, c.Close())
	rest(t, c)
	assert.ErrorIs(t, c.AnswerPermission(ctx(t), &harness.PermissionAnswer{ID: "p1", Allow: true}), harness.ErrStopping)

	adopt := adapter.Adopter(r.base, &registry.Descriptor{Name: "test"}, "test", func() *askingCodec { return &askingCodec{} })
	conv, err := adopt(ctx(t), agent, "")
	require.NoError(t, err)
	d := conv.(*rpcdriver.Conversation)
	t.Cleanup(func() { _ = d.Stop(context.Background(), true) })
	nextIs(t, d, "ready")
	nextIs(t, d, "turn started") // the Send opened one
	ev = next(t, d)
	require.Equal(t, harness.PermissionAsked, ev.Kind, "asked again")
	assert.Equal(t, "p1", ev.Permission.ID)
	assert.Equal(t, []string{"p1"}, d.PendingPermissions())
	require.NoError(t, d.AnswerPermission(ctx(t), &harness.PermissionAnswer{ID: "p1", Allow: true}))
	assert.Equal(t, harness.PermissionClosed, next(t, d).Kind)
	assert.Empty(t, d.PendingPermissions())
	assert.Contains(t, summary(next(t, d)), ":answered", "the answer reached the harness")
}

// wireRestorerCodec is countingCodec that also takes the new wire after
// Restore, as a codec with carried timers does.
type wireRestorerCodec struct {
	countingCodec
	restored chan *rpcdriver.Wire
}

func (c *wireRestorerCodec) Restored(w *rpcdriver.Wire) { c.restored <- w }

func TestAdoptGivesARestoredCodecItsWire(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.options()
	o.Codec = &wireRestorerCodec{}
	c := r.startWith(o)
	nextIs(t, c, "ready")
	require.NoError(t, c.Close())
	rest(t, c)

	restored := make(chan *rpcdriver.Wire, 1)
	adopt := adapter.Adopter(r.base, &registry.Descriptor{Name: "test"}, "test", func() *wireRestorerCodec {
		return &wireRestorerCodec{restored: restored}
	})
	conv, err := adopt(ctx(t), agent, "")
	require.NoError(t, err)
	d := conv.(*rpcdriver.Conversation)
	t.Cleanup(func() { _ = d.Stop(context.Background(), true) })
	nextIs(t, d, "ready")
	assert.NotNil(t, <-restored)
}

// plainCodec is countingCodec without Snapshotter: its state can't be
// carried.
type plainCodec struct{ c countingCodec }

func (p *plainCodec) Open(ctx context.Context, w *rpcdriver.Wire, next func(context.Context) ([]byte, error)) (string, error) {
	return p.c.Open(ctx, w, next)
}

func (p *plainCodec) Send(ctx context.Context, w *rpcdriver.Wire, msg *harness.Message, steer bool) error {
	return p.c.Send(ctx, w, msg, steer)
}

func (p *plainCodec) Interrupt(ctx context.Context, w *rpcdriver.Wire) error {
	return p.c.Interrupt(ctx, w)
}

func (p *plainCodec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	return p.c.Decode(line, w)
}

// garbledCodec snapshots to something that isn't JSON.
type garbledCodec struct{ countingCodec }

func (*garbledCodec) Snapshot() (json.RawMessage, error) { return json.RawMessage("{"), nil }

// A session whose codec can't carry its state, or whose state can't be
// written down, is refused, and runs on.
func TestCloseRefusesStateItCantCarry(t *testing.T) {
	t.Parallel()
	for name, codec := range map[string]rpcdriver.Codec{"plain": &plainCodec{}, "garbled": &garbledCodec{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			o := r.options()
			o.Codec = codec
			c := r.startWith(o)
			nextIs(t, c, "ready")
			assert.Error(t, c.Close())
			say(t, c, "say on")
			nextIs(t, c, "1:on")
		})
	}
}

// Adopt refuses a codec that can't restore, and a handoff that isn't its
// own, before it touches the process.
func TestAdoptRefusesWhatItCantRestore(t *testing.T) {
	t.Parallel()
	o := &rpcdriver.Options{Harness: "test", Codec: &plainCodec{}, Logger: slog.New(slog.DiscardHandler)}
	_, err := rpcdriver.Adopt(ctx(t), o, nil, &rpcdriver.Handoff{State: json.RawMessage("{}")})
	assert.Error(t, err)
	o.Codec = &countingCodec{}
	_, err = rpcdriver.Adopt(ctx(t), o, nil, &rpcdriver.Handoff{State: json.RawMessage("[")})
	assert.ErrorContains(t, err, "reading the handoff")
}

// A harness that has stopped reading its input can't be let go of with
// input still queued for it, which would be lost: the session runs on,
// for the caller to stop.
func TestCloseRefusesAHarnessNotReadingItsInput(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	fake := clock.NewFake(time.Unix(0, 0))
	o := r.options()
	o.Clock = fake
	c := r.startWith(o)
	nextIs(t, c, "ready")
	say(t, c, "deaf")
	nextIs(t, c, "1:deaf")
	// More than the FIFO holds, so some stays queued. The Send doesn't
	// wait to see it written.
	gone, cancel := context.WithCancel(ctx(t))
	cancel()
	require.NoError(t, c.Send(gone, &harness.Message{Text: strings.Repeat("x", 1<<20)}))

	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	fake.BlockUntil(1) // Close waits on its flush deadline
	fake.Advance(time.Minute)
	assert.ErrorContains(t, <-closed, "isn't reading its input")
	assert.Empty(t, c.PendingPermissions())
	require.NoError(t, c.Stop(ctx(t), true))
	assert.Equal(t, []string{"exited"}, rest(t, c), "it ran on, and is stopped")
}

// unansweredCodec keeps every message it was sent as unanswered, and fails
// the session on the line "fatal".
type unansweredCodec struct {
	countingCodec
	mu      sync.Mutex
	pending []*harness.Message
}

func (c *unansweredCodec) Send(ctx context.Context, w *rpcdriver.Wire, msg *harness.Message, mid bool) error {
	c.mu.Lock()
	c.pending = append(c.pending, msg)
	c.mu.Unlock()
	return c.countingCodec.Send(ctx, w, msg, mid)
}

func (c *unansweredCodec) Unanswered() []*harness.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*harness.Message(nil), c.pending...)
}

func (c *unansweredCodec) Decode(line []byte, w *rpcdriver.Wire) ([]harness.Event, error) {
	if string(line) == "fatal" {
		return nil, fmt.Errorf("%w: broken", rpcdriver.ErrFatal)
	}
	return c.countingCodec.Decode(line, w)
}

func TestUnansweredPromptsCarriedByAHandoffAreNotUndelivered(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.options()
	o.Codec = &unansweredCodec{}
	c := r.startWith(o)
	nextIs(t, c, "ready")
	say(t, c, "say pending")
	assert.Len(t, c.Undelivered(), 1, "before the handoff the unanswered prompt is unsent work")
	require.NoError(t, c.Close())
	assert.Empty(t, c.Undelivered(), "the adopter carries the prompt and waits on its timer")
}

func TestUnansweredPromptsAreUndeliveredWhenTheSessionFails(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.options()
	o.Codec = &unansweredCodec{}
	c := r.startWith(o)
	nextIs(t, c, "ready")
	say(t, c, "say fatal")
	ev := next(t, c)
	require.Equal(t, harness.Exited, ev.Kind)
	require.ErrorIs(t, ev.Err, rpcdriver.ErrFatal)
	held := c.Undelivered()
	require.Len(t, held, 1)
	assert.Equal(t, "say fatal", held[0].Text)
}
