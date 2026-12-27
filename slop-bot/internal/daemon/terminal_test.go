package daemon

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/fake/faketest"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestMain(m *testing.M) { faketest.Main(m) }

type scripted struct{ harness.AIHarness }

func (h scripted) Start(ctx context.Context, ws *harness.Workspace, resume *harness.ConversationRef) (harness.Conversation, error) {
	faketest.FakeEnv(ws.Env)
	ws.Env["PRIVATE_TEST"] = "never-broadcast"
	return h.AIHarness.Start(ctx, ws, resume)
}

func terminalBrowser(t *testing.T, p *paths.Paths, rig *faketest.TUI) *browser {
	t.Helper()
	return browserWith(t, p, func(_ *Daemon, ctl *fake.Controller) *registry.Driver { return scriptedDriver(t, ctl, rig) })
}

func scriptedDriver(t *testing.T, ctl *fake.Controller, rig *faketest.TUI) *registry.Driver {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	return &registry.Driver{Build: func(deps *registry.Deps) harness.AIHarness {
		if rig != nil {
			return scripted{rig.Harness}
		}
		return scripted{&fake.Harness{InProcess: true, Binary: bin, Control: ctl.Socket(), Logger: deps.Logger, Clock: deps.Clock}}
	}}
}

type worker struct {
	*browser
	t   *testing.T
	ctx context.Context
	id  string
	rpc *fake.Session
}

func startWorker(t *testing.T, b *browser, ctl *fake.Controller) *worker {
	t.Helper()
	ctx := testwait.Context(t, "the worker's steps")
	b.file(t, &api.NewTicket{Title: "terminal", Status: "open", Assign: true})
	rpc, err := ctl.Next(ctx)
	require.NoError(t, err)
	_, err = rpc.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	_, err = rpc.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	dash := b.dashboard(t)
	require.Len(t, dash.Agents, 1)
	return &worker{browser: b, t: t, ctx: ctx, id: dash.Agents[0].Id, rpc: rpc}
}

func (w *worker) event(name string) {
	w.t.Helper()
	var seq int64
	for {
		events, err := w.d.state.Events.Follow(w.ctx, seq, 128)
		require.NoError(w.t, err)
		for _, e := range events {
			if string(e.Type) == name {
				return
			}
			seq = e.Seq
		}
	}
}

func (w *worker) terminal() *pb.GetTerminalResponse {
	w.t.Helper()
	r, err := w.GetTerminal(w.ctx, &pb.GetTerminalRequest{Agent: w.id, Prepare: true})
	require.NoError(w.t, err)
	return r
}

func (w *worker) dial(path, protocol, origin string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(w.ctx, "ws://"+w.d.web.Addr()+"/terminal/"+path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {origin}}, Subprotocols: []string{protocol},
	})
}

func (w *worker) open(protocol string) *websocket.Conn {
	w.t.Helper()
	c, _, err := w.dial(w.id, protocol, "http://"+w.d.web.Addr())
	require.NoError(w.t, err)
	w.t.Cleanup(func() { _ = c.CloseNow() })
	w.status(c, `{"state":"attaching"}`)
	return c
}

func (w *worker) status(c *websocket.Conn, want string) {
	w.t.Helper()
	for {
		typ, data, err := c.Read(w.ctx)
		require.NoError(w.t, err)
		assert.NotContains(w.t, string(data), "never-broadcast")
		if typ == websocket.MessageText {
			require.JSONEq(w.t, want, string(data))
			return
		}
	}
}

func (w *worker) handover(protocol string) *websocket.Conn {
	w.t.Helper()
	c := w.open(protocol)
	w.event(agents.EventAttaching)
	_, err := w.rpc.Do(w.ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(w.t, err)
	return c
}

func (w *worker) awaitTUI(c *websocket.Conn) *fake.Session {
	w.t.Helper()
	w.status(c, `{"state":"attached"}`)
	tui, err := w.ctl.Next(w.ctx)
	require.NoError(w.t, err)
	require.True(w.t, tui.TUI)
	assert.Equal(w.t, w.rpc.ID, tui.ID)
	return tui
}

func TestTerminalHandover(t *testing.T) {
	t.Parallel()
	b := terminalBrowser(t, testPaths(t), nil)
	w := startWorker(t, b, b.ctl)
	ctx := w.ctx
	_, err := w.rpc.Do(ctx, fake.Command{Cmd: fake.CmdPermission, Request: "req", Tool: "Bash", Text: `{"command":"example"}`})
	require.NoError(t, err)
	w.event(agents.EventAsked)
	info := w.terminal()
	require.Equal(t, "handover", info.Mode)
	other := w.terminal()
	c := w.open(info.Protocol)
	w.event(agents.EventAttaching)
	// The agent's status, which has the holder, is published after the event
	// is logged.
	testwait.Until(t, "the browser to hold the terminal", func() bool {
		r, err := w.GetTerminal(ctx, &pb.GetTerminalRequest{Agent: w.id})
		require.NoError(t, err)
		return r.Holder == "web"
	})
	ask, err := b.d.state.Messages.OpenPermissionAsk(ctx, ident.AgentID(w.id), "req")
	require.NoError(t, err)
	require.NoError(t, b.d.agents.AnswerPermission(ctx, ident.UserPrincipal(), ask.ID, false, "denied"))
	_, err = w.rpc.Expect(ctx, fake.RepPermission)
	require.NoError(t, err)
	_, err = w.rpc.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	tui := w.awaitTUI(c)
	assert.Empty(t, w.terminal().Protocol)
	_, err = control.OpenStream(ctx, b.cli, api.AttachRoute, &api.AttachRequest{Holder: "another"}, control.Params(w.id))
	require.Error(t, err)
	w.status(w.open(other.Protocol), `{"state":"refused"}`)
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"cols":90,"rows":30}`)))
	require.NoError(t, c.Write(ctx, websocket.MessageBinary, []byte("example\r")))
	input, err := tui.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "example", input.Text)
	_, err = b.d.agents.Tell(ctx, ident.UserPrincipal(), w.id, "held instruction", false)
	require.NoError(t, err)
	out, err := control.Call(ctx, b.cli, api.DetachRoute, nil, control.Params(w.id))
	require.NoError(t, err)
	assert.Equal(t, "resumed", out.Outcome)
	w.status(c, `{"state":"detached","result":"resumed"}`)
	back, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	assert.True(t, back.Resumed)
	assert.Equal(t, w.rpc.ID, back.ID)
	msg, err := back.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(msg.Text, "held instruction"))
	pending, err := b.d.state.Messages.Pending(ctx, state.AgentParty(ident.AgentID(w.id)))
	require.NoError(t, err)
	assert.Empty(t, pending)
}

func TestTerminalJoin(t *testing.T) {
	t.Parallel()
	rig := faketest.NewTUI(t, &faketest.TUIOptions{HookTrust: testwait.Limit, ConfirmTimeout: testwait.Limit})
	b := terminalBrowser(t, testPaths(t), rig)
	w := startWorker(t, b, rig.Ctl)
	info := w.terminal()
	require.Equal(t, "join", info.Mode)
	c := w.open(info.Protocol)
	w.status(c, `{"state":"attached"}`)
	typ, data, err := c.Read(w.ctx)
	require.NoError(t, err)
	require.Equal(t, websocket.MessageBinary, typ)
	require.NotEmpty(t, data)
	require.NoError(t, c.Write(w.ctx, websocket.MessageBinary, []byte("joined\r")))
	msg, err := w.rpc.Await(w.ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Equal(t, "joined", msg.Text)
	require.NoError(t, c.Write(w.ctx, websocket.MessageText, []byte("detach")))
	w.status(c, `{"state":"detached","result":"resumed"}`)
	c = w.open(w.terminal().Protocol)
	w.status(c, `{"state":"attached"}`)
	require.NoError(t, c.Write(w.ctx, websocket.MessageBinary, []byte(fake.TUIQuit+"\r")))
	_, err = w.rpc.Await(w.ctx, fake.RepQuit)
	require.NoError(t, err)

	w.status(c, `{"state":"detached","result":"resumed"}`)
	assert.Empty(t, w.terminal().Holder)
}

func TestTerminalHandshake(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	w := startWorker(t, b, b.ctl)
	_, err := b.GetTerminal(w.ctx, &pb.GetTerminalRequest{Agent: "1", Prepare: true})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	protocol := w.terminal().Protocol
	origin := "http://" + b.d.web.Addr()
	refused := func(path, from string) {
		t.Helper()
		c, r, err := w.dial(path, protocol, from)
		if c != nil {
			_ = c.CloseNow()
		}
		require.Error(t, err)
		require.NotNil(t, r)
		_ = r.Body.Close()
		assert.GreaterOrEqual(t, r.StatusCode, 400)
	}
	refused("another", origin)
	refused(w.id, "http://example.invalid")
	refused(w.id, "")
	refused(w.id+"?command=anything", origin)
	stale := w.terminal().Protocol
	c := w.handover(protocol)
	w.status(c, `{"state":"failed","result":"resumed"}`)
	refused(w.id, origin)
	w.status(w.open(stale), `{"state":"refused"}`)
	assert.Empty(t, w.terminal().Holder)
}

func TestTerminalDisconnect(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := terminalBrowser(t, p, nil)
	w := startWorker(t, b, b.ctl)
	c := w.handover(w.terminal().Protocol)
	w.awaitTUI(c)
	require.NoError(t, c.CloseNow())
	w.awaitResume()
}

func (w *worker) awaitResume() {
	w.t.Helper()
	// The event is written before the actor publishes its new status.
	// Check the durable lease and the worker that received the hand-back.
	w.event(agents.EventHandedBack)
	resumed, err := w.ctl.Next(w.ctx)
	require.NoError(w.t, err)
	assert.True(w.t, resumed.Resumed)
	assert.Equal(w.t, w.rpc.ID, resumed.ID)
	_, err = resumed.Await(w.ctx, fake.RepUser)
	require.NoError(w.t, err)
	a, err := w.d.state.Agents.Get(w.ctx, ident.AgentID(w.id))
	require.NoError(w.t, err)
	assert.Nil(w.t, a.Lease)
}

func TestTerminalRestart(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	clk := clock.NewFake(time.Now())
	b := clockedBrowser(t, p, clk)
	w := startWorker(t, b, b.ctl)
	c := w.handover(w.terminal().Protocol)
	w.awaitTUI(c)
	require.NoError(t, b.stop())
	w.status(c, `{"state":"stopping"}`)
	next := clockedBrowser(t, p, clk)
	w.browser = next
	a, err := next.d.state.Agents.Get(w.ctx, ident.AgentID(w.id))
	require.NoError(t, err)
	require.NotNil(t, a.Lease)
	assert.Equal(t, "web", w.terminal().Holder)
	_, err = control.OpenStream(w.ctx, next.cli, api.AttachRoute, &api.AttachRequest{Reattach: true, Holder: a.Lease.Holder}, control.Params(w.id))
	require.Error(t, err)
	_, err = control.Call(w.ctx, next.cli, api.HandBackRoute, &api.HandBack{Holder: a.Lease.Holder}, control.Params(w.id))
	require.ErrorIs(t, err, agents.ErrNotAttached)
	clk.Advance(2 * time.Second)
	w.awaitResume()
}

func TestTerminalCLIHolder(t *testing.T) {
	t.Parallel()
	b := terminalBrowser(t, testPaths(t), nil)
	w := startWorker(t, b, b.ctl)
	protocol := w.terminal().Protocol
	stream, err := control.OpenStream(w.ctx, b.cli, api.AttachRoute, &api.AttachRequest{Holder: "private-cli", Now: true}, control.Params(w.id))
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()
	_, err = stream.Next()
	require.NoError(t, err)
	info := w.terminal()
	assert.Equal(t, "cli", info.Holder)
	assert.Empty(t, info.Protocol)
	assert.NotContains(t, info.String(), "private-cli")
	w.status(w.open(protocol), `{"state":"refused"}`)
	_, err = control.Call(w.ctx, b.cli, api.HandBackRoute, &api.HandBack{Holder: "private-cli"}, control.Params(w.id))
	require.NoError(t, err)
}

func clockedBrowser(t *testing.T, p *paths.Paths, clk clock.Clock) *browser {
	t.Helper()
	return browserWith(t, p, func(d *Daemon, ctl *fake.Controller) *registry.Driver {
		d.opts.Clock = clk
		d.opts.Config.Agents.AttachLease = config.Duration(time.Second)
		return scriptedDriver(t, ctl, nil)
	})
}

func TestTerminalLostBrowser(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Now())
	b := clockedBrowser(t, testPaths(t), clk)
	w := startWorker(t, b, b.ctl)
	old := w.terminal().Protocol
	clk.Advance(30 * time.Second)
	_, r, err := w.dial(w.id, old, "http://"+b.d.web.Addr())
	require.Error(t, err)
	require.NotNil(t, r)
	_ = r.Body.Close()
	assert.Equal(t, http.StatusForbidden, r.StatusCode)
	c := w.handover(w.terminal().Protocol)
	w.awaitTUI(c)
	// No reader to reply to Ping, even though TCP remains open.
	clk.Advance(time.Second)
	w.awaitResume()
}
