package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness"
	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/agentspec"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type scripted struct {
	*fake.Harness
	ws  *harness.Workspace
	err error
	// starting, when set, is closed by Start, which then fails with err once
	// its context ends, as a harness killed while it starts does.
	starting chan struct{}
}

func (h *scripted) Start(ctx context.Context, ws *harness.Workspace, ref *harness.ConversationRef) (harness.Conversation, error) {
	h.ws = ws
	if h.starting != nil {
		close(h.starting)
		<-ctx.Done()
	}
	if h.err != nil {
		return nil, h.err
	}
	return h.Harness.Start(ctx, ws, ref)
}

type fixture struct {
	*Runtime
	ctx context.Context
	ctl *fake.Controller
	h   *scripted
	cfg *config.Config
	t   *testing.T
}

func setup(t *testing.T) *fixture {
	ctx := t.Context()
	log := slog.New(slog.DiscardHandler)
	history, err := conversation.Open(ctx, &paths.Paths{Data: paths.Dir{Path: t.TempDir()}}, clock.Real{}, log)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, history.Close()) })
	ctl, err := fake.NewController()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ctl.Close()) })
	h := &scripted{Harness: &fake.Harness{InProcess: true, Control: ctl.Socket(), Clock: clock.Real{}, Logger: log}}
	cfg := &config.Config{WorkspaceDir: t.TempDir(), Harnesses: map[string]*config.HarnessConfig{"fake": {Model: "fallback"}}}
	git := gitxtest.New(t)
	wts, err := worktree.NewManager(&worktree.Options{WorkspaceDir: cfg.WorkspaceDir, Repos: cfg, Git: git, Reviews: noReviews{}, Names: oldNames{}, Logger: log})
	require.NoError(t, err)
	r := New(&Options{History: history, Current: func() *config.Config { return cfg }, Driver: func(string, *config.HarnessConfig) harness.AIHarness { return h },
		Git: git, Worktrees: wts, CLI: "slop-bot"})
	require.NoError(t, r.Start(ctx))
	t.Cleanup(func() { require.NoError(t, r.Stop(context.Background())) })
	return &fixture{r, testwait.Context(t, "the runtime's steps"), ctl, h, cfg, t}
}

func (f *fixture) create(scope conversation.Scope, s conversation.Settings) int64 {
	f.t.Helper()
	s.Harness = "fake"
	c, err := f.opts.History.Create(f.ctx, &conversation.New{Title: "chat", Scope: scope, Settings: s})
	require.NoError(f.t, err)
	return c.ID
}

func (f *fixture) chat() int64 {
	return f.create(conversation.Scope{Kind: conversation.Global}, conversation.Settings{})
}

func (f *fixture) submit(p Prompt) *Turn {
	f.t.Helper()
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	turn, err := f.Submit(ctx, ident.UserPrincipal(), p)
	require.NoError(f.t, err)
	return turn
}

func (f *fixture) session(turn *Turn) (*fake.Session, string) {
	f.t.Helper()
	s, err := f.ctl.Next(f.ctx)
	require.NoError(f.t, err)
	rep, err := s.Await(f.ctx, fake.RepUser)
	require.NoError(f.t, err)
	assert.Equal(f.t, "user", rep.From)
	_, err = s.Do(f.ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(f.t, err)
	select {
	case <-turn.Started():
	case <-turn.Done():
		f.t.Fatal(turn.Wait())
	case <-f.ctx.Done():
		f.t.Fatal(f.ctx.Err())
	}
	return s, rep.Text
}

func (f *fixture) rows(id int64) []conversation.Message {
	f.t.Helper()
	rows, err := f.opts.History.History(f.ctx, id, 0, 100)
	require.NoError(f.t, err)
	return rows
}

func TestTurnAndPark(t *testing.T) {
	t.Parallel()
	f := setup(t)
	p := Prompt{ConversationID: f.chat(), RequestID: "1", Text: "hello"}
	turn := f.submit(p)
	s, text := f.session(turn)
	assert.Equal(t, p.Text, text)
	assert.False(t, s.Resumed)
	assert.Equal(t, Fresh, turn.Kind)
	ws := f.h.ws
	assert.True(t, ws.Permissive)
	assert.Empty(t, ws.Ticket)
	assert.Equal(t, ident.AgentID("chat-1"), ws.Agent)
	assert.Equal(t, "fallback", ws.Model)
	assert.Contains(t, ws.Briefing, "developer orchestrator")
	assert.Contains(t, ws.Briefing, "[reviews](review:ID)")
	assert.Contains(t, ws.Briefing, "give advice only")
	assert.Equal(t, map[string]string{api.AgentTokenEnv: ""}, ws.Env)
	require.NoError(t, turn.Steer(f.ctx, "2", "focus"))
	rep, err := s.Await(f.ctx, fake.RepUser)
	require.NoError(t, err)
	assert.True(t, rep.MidTurn)
	assert.Equal(t, "focus", rep.Text)
	require.ErrorIs(t, turn.Steer(f.ctx, "2", "focus"), ErrReplay)
	require.ErrorIs(t, turn.Steer(f.ctx, "2", "other"), conversation.ErrConflict)
	for _, cmd := range []fake.Command{
		{Cmd: fake.CmdToolStart, Tool: "lookup", Text: "private"},
		{Cmd: fake.CmdToolEnd, Tool: "lookup", Text: "secret"},
		{Cmd: fake.CmdText, Text: "answer"},
		{Cmd: fake.CmdTurnEnd},
	} {
		_, err = s.Do(f.ctx, cmd)
		require.NoError(t, err)
	}
	require.NoError(t, turn.Wait())
	_, err = s.Await(f.ctx, fake.RepStdinClosed)
	require.NoError(t, err)
	require.ErrorIs(t, turn.Steer(f.ctx, "3", "late"), harness.ErrExited)
	rows := f.rows(p.ConversationID)
	require.Len(t, rows, 5)
	assert.Equal(t, "tool_started lookup", rows[2].Body)
	assert.Equal(t, "tool_ended lookup", rows[3].Body)
	assert.Equal(t, "answer", rows[4].Body)
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, ErrReplay)
	p.Text = "changed"
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, conversation.ErrConflict)
	p.RequestID = "3"
	next := f.submit(p)
	again, _ := f.session(next)
	assert.True(t, again.Resumed)
	assert.Equal(t, s.ID, again.ID)
	assert.Equal(t, Resumed, next.Kind)
	turn.Cancel()
	_, err = again.Do(f.ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	require.NoError(t, next.Wait())
}

func TestRejectedResumeNeedsChoice(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.chat()
	p := Prompt{ConversationID: id, RequestID: "1", Text: "old"}
	_, err := f.Submit(f.ctx, ident.UserPrincipal(), Prompt{ConversationID: id, Continue: true})
	require.ErrorIs(t, err, conversation.ErrInvalid)
	require.NoError(t, f.opts.History.Update(f.ctx, id, &conversation.Change{NativeID: new(fake.MissingID)}))
	require.ErrorIs(t, f.submit(p).Wait(), ErrContinuation)
	c, err := f.opts.History.Get(f.ctx, id)
	require.NoError(t, err)
	assert.Empty(t, c.NativeID)
	assert.False(t, c.Live)
	p.RequestID = "2"
	p.Text = "next"
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, ErrContinuation)
	p.Continue = true
	turn := f.submit(p)
	s, text := f.session(turn)
	assert.False(t, s.Resumed)
	assert.Equal(t, Continued, turn.Kind)
	assert.Contains(t, text, "old")
	assert.True(t, strings.HasSuffix(text, "Current request:\nnext"))
	turn.Cancel()
	require.ErrorIs(t, turn.Wait(), context.Canceled)
	rows := f.rows(id)
	require.Len(t, rows, 5)
	assert.Equal(t, "next", rows[2].Body)
	assert.Contains(t, rows[3].Body, "new native session")
	assert.Contains(t, rows[4].Body, "cancelled")
}

func TestTurnFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		cmd  fake.Command
		want error
	}{
		{fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "failed"}, ErrFailed},
		{fake.Command{Cmd: fake.CmdExit, Code: 8}, harness.ErrExited},
		{fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "interrupted"}, context.Canceled},
		{fake.Command{Cmd: fake.CmdPermission, Request: "r", Tool: "shell", Text: "{}"}, ErrFailed},
	} {
		t.Run(tc.cmd.Cmd+tc.cmd.Outcome, func(t *testing.T) {
			f := setup(t)
			f.h.NoSteer = true
			id := f.chat()
			turn := f.submit(Prompt{ConversationID: id, RequestID: "1", Text: "run"})
			s, _ := f.session(turn)
			require.ErrorIs(t, turn.Steer(f.ctx, "2", "late"), ErrSteer)
			_, err := s.Do(f.ctx, tc.cmd)
			require.NoError(t, err)
			require.ErrorIs(t, turn.Wait(), tc.want)
			rows := f.rows(id)
			require.Len(t, rows, 2)
			assert.Equal(t, "system", rows[1].Role)
			c, err := f.opts.History.Get(f.ctx, id)
			require.NoError(t, err)
			assert.False(t, c.Live)
			assert.Equal(t, s.ID, c.NativeID)
		})
	}
}

// Stopping a turn kills its harness, whose own error can come back before the
// stop does. The turn was still cancelled: it didn't fail, and the session it
// was resuming isn't gone.
func TestAStoppedTurnIsCancelledWhateverItsHarnessSays(t *testing.T) {
	t.Parallel()
	for _, said := range []error{errors.New("signal: killed"), harness.ErrConversationGone} {
		t.Run(said.Error(), func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.h.starting = make(chan struct{})
			f.h.err = said
			id := f.chat()
			native := "native"
			require.NoError(t, f.opts.History.Update(f.ctx, id, &conversation.Change{NativeID: &native}))
			turn := f.submit(Prompt{ConversationID: id, RequestID: "1", Text: "run"})
			<-f.h.starting
			require.NoError(t, f.Stop(f.ctx))
			require.ErrorIs(t, turn.Wait(), context.Canceled)
			rows := f.rows(id)
			require.Len(t, rows, 2)
			assert.Contains(t, rows[1].Body, "Turn cancelled.")
			c, err := f.opts.History.Get(f.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, native, c.NativeID)
		})
	}
}

func TestUnavailableModel(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.create(conversation.Scope{Kind: conversation.Global}, conversation.Settings{Model: "missing", Effort: "high", Mode: conversation.Management})
	f.h.err = errors.New("model unavailable: private diagnostic")
	turn := f.submit(Prompt{ConversationID: id, RequestID: "1", Text: "run"})
	require.ErrorIs(t, turn.Wait(), f.h.err)
	assert.Equal(t, "missing", f.h.ws.Model)
	assert.Equal(t, "high", f.h.ws.Effort)
	assert.True(t, f.h.ws.Permissive)
	assert.Contains(t, f.h.ws.Briefing, "Coordinate tickets")
	assert.NotContains(t, f.rows(id)[1].Body, "private")
}

func TestAdmissionAndStop(t *testing.T) {
	t.Parallel()
	f := setup(t)
	p := Prompt{ConversationID: f.chat(), RequestID: "1", Text: "run"}
	_, err := f.Submit(f.ctx, ident.AgentPrincipal("agent", "7"), p)
	require.ErrorIs(t, err, tickets.ErrNotPermitted)
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), Prompt{})
	require.ErrorIs(t, err, conversation.ErrMissing)
	a := f.submit(p)
	f.session(a)
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, conversation.ErrUnavailable)
	b := f.submit(Prompt{ConversationID: f.chat(), RequestID: "1", Text: "more"})
	f.session(b)
	p.ConversationID = f.chat()
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, ErrCapacity)
	assert.Empty(t, f.rows(p.ConversationID))
	require.NoError(t, f.Stop(f.ctx))
	<-f.Exited()
	require.ErrorIs(t, a.Wait(), context.Canceled)
	require.ErrorIs(t, b.Wait(), context.Canceled)
	_, err = f.Submit(f.ctx, ident.UserPrincipal(), p)
	require.ErrorIs(t, err, ErrStopped)
}

func TestWorkspace(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := t.TempDir()
	f.cfg.Repos = []config.Repo{{Name: "demo", Path: dir}}
	c := &conversation.Conversation{Scope: conversation.Repository, Target: "demo", Settings: conversation.Settings{Harness: "fake"}}
	check := func(want error) {
		t.Helper()
		_, err := f.prepare(f.ctx, c)
		require.ErrorIs(t, err, want)
	}
	check(ErrWorkspace)
	id := f.create(conversation.Scope{Kind: conversation.Repository, Target: "demo"}, conversation.Settings{})
	_, err := f.Submit(f.ctx, ident.UserPrincipal(), Prompt{ConversationID: id, RequestID: "missing", Text: "inspect"})
	require.ErrorIs(t, err, ErrWorkspace)
	assert.Empty(t, f.rows(id))
	for _, args := range [][]string{{"init"}, {"commit", "--allow-empty", "-m", "base"}} {
		_, err := f.opts.Git.Run(f.ctx, dir, args...)
		require.NoError(t, err)
	}
	l, err := f.prepare(f.ctx, c)
	require.NoError(t, err)
	assert.Equal(t, dir, l.ws.Dir)
	assert.Equal(t, "demo", f.fileTarget(c, l).Repo)
	c.Settings.Directory = f.cfg.WorkspaceDir
	check(ErrWorkspace)
	c.Target = "unknown"
	check(ErrWorkspace)
	c.Scope = conversation.Ticket
	c.Target = "7"
	ticket := &tickets.Ticket{ID: "7", Repos: []string{"demo"}}
	missing := errors.New("no ticket")
	f.opts.Ticket = func(context.Context, ident.TicketID) (*tickets.Ticket, error) { return nil, missing }
	check(missing)
	f.opts.Ticket = func(context.Context, ident.TicketID) (*tickets.Ticket, error) { return ticket, nil }
	c.Settings.Directory = "relative"
	check(ErrWorkspace)
	c.Settings.Directory = t.TempDir()
	check(ErrWorkspace)
	c.Settings.Directory = filepath.Join(f.cfg.WorkspaceDir, "t7-demo")
	check(ErrWorkspace)
	wts, err := f.opts.Worktrees.Create(f.ctx, "7", ticket.Repos, "demo")
	require.NoError(t, err)
	l, err = f.prepare(f.ctx, c)
	require.NoError(t, err)
	assert.Equal(t, wts[0].Path, l.ws.Dir)
	require.NoError(t, os.Remove(filepath.Join(wts[0].Path, ".git")))
	check(ErrWorkspace)
	require.NoError(t, os.Remove(wts[0].Path))
	require.NoError(t, os.Symlink(dir, wts[0].Path))
	check(ErrWorkspace)
	c.Settings.Directory = dir
	ticket.Repos = nil
	check(ErrWorkspace)
	c.Settings.Harness = "unknown"
	check(agentspec.ErrInvalid)
	c.Settings.Harness = "fake"
	c.Settings.Model = "--extra-flag"
	check(conversation.ErrInvalid)
	c.Settings.Model = ""
	f.opts.Driver = func(string, *config.HarnessConfig) harness.AIHarness { return nil }
	check(ErrDriver)
}

func TestContinuationKeepsRecentContext(t *testing.T) {
	t.Parallel()
	history := []conversation.Message{{Role: "user", Body: "older"}}
	for range 10 {
		history = append(history, conversation.Message{Role: "assistant", Body: strings.Repeat("a", 4096)})
	}
	history = append(history, conversation.Message{Role: "tool", Body: "latest"})
	got := continuation(history, "request")
	assert.NotContains(t, got, "older")
	assert.Contains(t, got, "latest")
	assert.Less(t, len(got), 33<<10)
}

func TestConfiguredSymlinks(t *testing.T) {
	t.Parallel()
	f := setup(t)
	parent := t.TempDir()
	link := filepath.Join(parent, "root")
	require.NoError(t, os.Symlink(f.cfg.WorkspaceDir, link))
	f.cfg.WorkspaceDir = link
	c := &conversation.Conversation{Scope: conversation.Global, Settings: conversation.Settings{Harness: "fake"}}
	_, err := f.prepare(f.ctx, c)
	assert.NoError(t, err)
	require.NoError(t, os.Remove(link))
	_, err = f.prepare(f.ctx, c)
	require.ErrorIs(t, err, ErrWorkspace)
	dir := t.TempDir()
	_, err = f.opts.Git.Run(f.ctx, dir, "init")
	require.NoError(t, err)
	repo := filepath.Join(parent, "repo")
	require.NoError(t, os.Symlink(dir, repo))
	f.cfg.Repos = []config.Repo{{Name: "demo", Path: repo}}
	c.Scope, c.Target = conversation.Repository, "demo"
	_, err = f.prepare(f.ctx, c)
	assert.NoError(t, err)
	c.Settings.Directory = dir
	_, err = f.prepare(f.ctx, c)
	require.ErrorIs(t, err, ErrWorkspace)
}

func TestControlBoundaries(t *testing.T) {
	t.Parallel()
	f := setup(t)
	agent := ident.AgentPrincipal("a", "1")
	user := ident.UserPrincipal()
	id := f.chat()
	m := &conversation.Send{Role: "user", Action: Queue, TurnID: 1, Body: "later"}
	require.ErrorIs(t, f.Direct(f.ctx, agent, id, m), tickets.ErrNotPermitted)
	require.ErrorIs(t, f.Direct(f.ctx, user, id, &conversation.Send{}), conversation.ErrInvalid)
	require.ErrorIs(t, f.Direct(f.ctx, user, id, m), conversation.ErrUnavailable)
	require.ErrorIs(t, f.StopTurn(agent, id, 1), tickets.ErrNotPermitted)
	require.ErrorIs(t, f.StopTurn(user, id, 1), conversation.ErrUnavailable)
	assert.Zero(t, f.Status(id))
	turn := f.submit(Prompt{ConversationID: id, RequestID: "start", Text: "start"})
	s, _ := f.session(turn)
	for i := range QueueLimit {
		m.RequestID = fmt.Sprint(i)
		require.NoError(t, f.Direct(f.ctx, user, id, m))
	}
	m.RequestID = "extra"
	require.ErrorIs(t, f.Direct(f.ctx, user, id, m), ErrCapacity)
	_, err := s.Do(f.ctx, fake.Command{Cmd: fake.CmdTurnEnd, Outcome: "failed"})
	require.NoError(t, err)
	require.ErrorIs(t, turn.Wait(), ErrFailed)
	assert.Zero(t, f.Status(id))
	assert.Len(t, f.rows(id), QueueLimit+2)
}

type exitedHarness struct{ harness.Conversation }

func (exitedHarness) Send(context.Context, *harness.Message) error { return harness.ErrExited }

func TestSteerExitAfterPersistence(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.chat()
	turn := &Turn{id: id, history: f.opts.History, current: 12, canSteer: true, ctx: f.ctx}
	m := &conversation.Send{Role: "user", TurnID: 12, Action: Steer, Body: "hold", RequestID: "steer"}
	require.ErrorIs(t, turn.accept(exitedHarness{}, m), harness.ErrExited)
	_, err := turn.history.Receipt(f.ctx, id, m)
	require.ErrorIs(t, err, conversation.ErrUnavailable)
	require.ErrorIs(t, turn.accept(exitedHarness{}, m), ErrReplay)
	rows := f.rows(id)
	require.Len(t, rows, 2)
	assert.Equal(t, "system", rows[1].Role)
	assert.Equal(t, m.TurnID, rows[1].TurnID)
	assert.Contains(t, rows[1].Body, "Steer delivery failed")
}

// noReviews is a forge with no review of any branch.
type noReviews struct{}

func (noReviews) BranchReviews(context.Context, string, []string) (map[string]*forge.Review, error) {
	return nil, nil
}

func (noReviews) HasForge(context.Context, string) bool { return false }

// oldNames names branches as before store ids, and records nothing.
type oldNames struct{}

func (oldNames) Prefix(_ context.Context, ticket ident.TicketID) (string, error) {
	return worktree.TicketBranches("", ticket), nil
}

func (oldNames) Branches(context.Context, ident.TicketID, string) (*worktree.Branches, error) {
	return &worktree.Branches{}, nil
}

func (oldNames) Record(context.Context, ident.TicketID, string, string) error     { return nil }
func (oldNames) RecordSeen(context.Context, ident.TicketID, string, string) error { return nil }
