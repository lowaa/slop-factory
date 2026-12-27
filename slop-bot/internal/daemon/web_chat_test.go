package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/webapitest"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

const (
	send         = pb.PromptAction_PROMPT_ACTION_SEND
	steer        = pb.PromptAction_PROMPT_ACTION_STEER
	queue        = pb.PromptAction_PROMPT_ACTION_QUEUE
	join         = pb.PromptAction_PROMPT_ACTION_JOIN
	continueChat = pb.PromptAction_PROMPT_ACTION_CONTINUE
)

func (b *browser) createChat(t *testing.T, key, scope, target string) *pb.Chat {
	t.Helper()
	r, err := b.CreateChat(t.Context(), &pb.CreateChatRequest{RequestId: key, Title: key, Scope: &pb.ChatScope{Kind: scope, Target: target}})
	require.NoError(t, err)
	return r.Chat
}

func (b *browser) history(t *testing.T, id int64) *pb.GetChatResponse {
	t.Helper()
	r, err := b.GetChat(t.Context(), &pb.GetChatRequest{Id: id})
	require.NoError(t, err)
	return r
}

func TestWebChatSettings(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	opts, err := b.GetChatOptions(ctx, &pb.GetChatOptionsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "claude-code", opts.DefaultHarness)
	require.Len(t, opts.Harnesses, 2)
	assert.True(t, opts.Harnesses[0].Available)
	assert.True(t, opts.Harnesses[1].TurnScopedSteer)
	assert.Equal(t, "example", opts.Harnesses[1].DefaultModel)
	dir := b.d.live.Current().Repos[0].Path
	assert.NotContains(t, opts.String(), dir)
	_, err = gitxtest.New(t).Run(ctx, dir, "init")
	require.NoError(t, err)
	c := b.createChat(t, "one", "repository", "demo")
	assert.Equal(t, "developer", c.Settings.Mode)
	assert.Equal(t, "demo", c.Scope.Target)
	ticket := b.file(t, &api.NewTicket{Title: "help", Repos: []string{"demo"}})
	d := b.createChat(t, "two", "ticket", ticket)
	settings := &pb.ChatSettings{Harness: "codex", Model: "provider/model", Effort: "high", Mode: "management", Repository: "demo"}
	edit := &pb.UpdateChatRequest{Id: d.Id, Settings: settings, Title: new("changed"), Pinned: new(true)}
	updated, err := b.UpdateChat(ctx, edit)
	require.NoError(t, err)
	assert.NotContains(t, updated.String(), dir)
	assert.Equal(t, settings.String(), updated.Chat.Settings.String())
	again := b.createChat(t, "two", "ticket", ticket)
	assert.Equal(t, d.Id, again.Id)
	assert.Equal(t, "changed", again.Title)
	assert.True(t, again.Pinned)
	scope := &pb.ChatScope{Kind: "global"}
	_, err = b.CreateChat(ctx, &pb.CreateChatRequest{RequestId: "two", Title: "different", Scope: scope})
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	_, err = b.UpdateChat(ctx, &pb.UpdateChatRequest{Id: d.Id, Archived: new(true)})
	require.NoError(t, err)
	assert.True(t, b.history(t, d.Id).Chat.Archived)
	_, err = b.SendPrompt(ctx, &pb.SendPromptRequest{Id: d.Id, RequestId: "a", Action: send, Text: "no"})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.Empty(t, b.history(t, d.Id).Messages)
	for _, v := range []*pb.ChatSettings{{Harness: "unknown"}, {Effort: "wrong"}, {Mode: "other"}, {Model: "--launch"}, {Repository: "../demo"}, {TicketWorktree: true}} {
		_, err = b.CreateChat(ctx, &pb.CreateChatRequest{RequestId: "bad", Scope: scope, Title: "x", Settings: v})
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), v)
	}
	settings.TicketWorktree = true
	_, err = b.UpdateChat(ctx, edit)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.NotContains(t, err.Error(), dir)
	_, err = b.CreateChat(ctx, &pb.CreateChatRequest{RequestId: "a", Scope: &pb.ChatScope{Kind: "ticket", Target: "999"}, Title: "x"})
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = b.CreateChat(ctx, &pb.CreateChatRequest{})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWebChatNamedOnce(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	made, err := b.CreateChat(ctx, &pb.CreateChatRequest{RequestId: "a", Title: "New chat", Unnamed: true, Scope: &pb.ChatScope{Kind: "global"}})
	require.NoError(t, err)
	assert.True(t, made.Chat.Unnamed)
	assert.False(t, b.createChat(t, "own", "global", "").Unnamed)
	name := &pb.UpdateChatRequest{Id: made.Chat.Id, Title: new("Mars"), IfUnnamed: true}
	named, err := b.UpdateChat(ctx, name)
	require.NoError(t, err)
	assert.Equal(t, "Mars", named.Chat.Title)
	assert.False(t, named.Chat.Unnamed)
	name.Title = new("Venus")
	_, err = b.UpdateChat(ctx, name)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, "Mars", b.history(t, made.Chat.Id).Chat.Title)
}

func TestWebChatHistory(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	a := b.createChat(t, "first", "global", "")
	c := b.createChat(t, "needle", "global", "")
	var ids []int64
	for i := range 35 {
		m, _, err := b.d.history.Append(ctx, a.Id, &conversation.Send{Role: "assistant", RequestID: fmt.Sprint(i), Body: fmt.Sprintf("needle %d", i), Artifacts: []conversation.ArtifactRef{{RevisionID: "0193a2b4-7c1d-7e2f-9a3b-4c5d6e7f8091"}}})
		require.NoError(t, err)
		ids = append(ids, m.ID)
	}
	ticket := b.file(t, &api.NewTicket{Title: "help", Repos: []string{"demo"}})
	other := b.createChat(t, "needle-elsewhere", "ticket", ticket)
	all, err := b.ListChats(ctx, &pb.ListChatsRequest{Search: "needle"})
	require.NoError(t, err)
	require.Len(t, all.Chats, 3)
	assert.Equal(t, other.Id, all.Chats[0].Id)
	_, err = b.ListChats(ctx, &pb.ListChatsRequest{Scope: &pb.ChatScope{}})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	q := &pb.ListChatsRequest{Scope: a.Scope, PageSize: 1, Search: "NEEDLE"}
	page, err := b.ListChats(ctx, q)
	require.NoError(t, err)
	require.Len(t, page.Chats, 1)
	assert.Equal(t, c.Id, page.Chats[0].Id)
	q.PageToken = page.NextPageToken
	page, err = b.ListChats(ctx, q)
	require.NoError(t, err)
	assert.Equal(t, a.Id, page.Chats[0].Id)
	q.PinnedOnly = true
	_, err = b.ListChats(ctx, q)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	q.PageToken = "!"
	_, err = b.ListChats(ctx, q)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	latest, err := b.GetChat(ctx, &pb.GetChatRequest{Id: a.Id, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, ids[34], latest.Cursor)
	assert.Equal(t, ids[33], latest.Older)
	older, err := b.GetChat(ctx, &pb.GetChatRequest{Id: a.Id, Before: latest.Older})
	require.NoError(t, err)
	assert.Len(t, older.Messages, 33)
	assert.Len(t, older.Messages[0].Artifacts, 1)
	_, err = b.GetChat(ctx, &pb.GetChatRequest{Id: c.Id, Before: ids[0]})
	assert.Equal(t, connect.CodeOutOfRange, connect.CodeOf(err))
	stream := b.chatStream(t, a.Id, 0)
	require.True(t, stream.Receive())
	assert.Len(t, stream.Msg().Messages, 32)
	require.True(t, stream.Receive())
	assert.Len(t, stream.Msg().Messages, 3)
	stale := b.chatStream(t, c.Id, ids[0])
	require.False(t, stale.Receive())
	assert.Equal(t, connect.CodeOutOfRange, connect.CodeOf(stale.Err()))
}

type chatStream = webapitest.Stream[pb.FollowChatResponse]

func (b *browser) chatStream(t *testing.T, id, after int64) *chatStream {
	t.Helper()
	ctx := testwait.Context(t, "the chat's steps")
	from, err := b.FollowChat(ctx, &pb.FollowChatRequest{Id: id, After: after})
	require.NoError(t, err)
	st := webapitest.Read(from)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func readUntil(t *testing.T, st *chatStream, done func(*pb.FollowChatResponse) bool) []*pb.ChatMessage {
	t.Helper()
	var msgs []*pb.ChatMessage
	for st.Receive() {
		batch := st.Msg()
		msgs = append(msgs, batch.Messages...)
		if done(batch) {
			return msgs
		}
	}
	t.Fatalf("stream ended: %v", st.Err())
	return nil
}

func idle(batch *pb.FollowChatResponse) bool { return !batch.Chat.Live }

func (b *browser) prompt(t *testing.T, id int64, key string, action pb.PromptAction, turn int64) int64 {
	t.Helper()
	r, err := b.SendPrompt(t.Context(), &pb.SendPromptRequest{Id: id, RequestId: key, Text: key, Action: action, TurnId: turn})
	require.NoError(t, err)
	return r.MessageId
}

func (b *browser) session(t *testing.T, ctx context.Context, expected string) *fake.Session {
	t.Helper()
	s, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	r, err := s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, r.Text, expected)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	return s
}

func TestWebChatTabsAndRestart(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	ctx := testwait.Context(t, "the chat's steps")
	id := b.createChat(t, "chat", "global", "").Id
	var wg sync.WaitGroup
	results := make([]int64, 6)
	for i := range results {
		wg.Go(func() {
			r, err := b.SendPrompt(ctx, &pb.SendPromptRequest{Id: id, RequestId: "one", Text: "one", Action: send})
			if assert.NoError(t, err) {
				results[i] = r.MessageId
			}
		})
	}
	wg.Wait()
	require.Positive(t, results[0])
	for _, n := range results {
		assert.Equal(t, results[0], n)
	}
	s := b.session(t, ctx, "one")
	st := b.chatStream(t, id, 0)
	msgs := readUntil(t, st, func(v *pb.FollowChatResponse) bool { return v.Chat.CanSteer })
	require.Len(t, msgs, 1)
	after := st.Msg().Cursor
	require.NoError(t, st.Close())
	_, err := s.Do(ctx, fake.Command{Cmd: fake.CmdText, Text: "while disconnected"})
	require.NoError(t, err)
	tabs := []*chatStream{b.chatStream(t, id, after), b.chatStream(t, id, after)}
	for _, cmd := range []fake.Command{{Cmd: fake.CmdToolStart, Tool: "lookup", Text: "canary"}, {Cmd: fake.CmdToolEnd, Tool: "lookup", Text: "canary"}, {Cmd: fake.CmdText, Text: "reply\nPASSWORD=canary"}} {
		_, err = s.Do(ctx, cmd)
		require.NoError(t, err)
	}
	var cursor int64
	for _, tab := range tabs {
		msgs = readUntil(t, tab, func(v *pb.FollowChatResponse) bool {
			for _, m := range v.Messages {
				if m.Body == "reply\n[redacted]" {
					return true
				}
			}
			return false
		})
		require.Len(t, msgs, 4)
		assert.Equal(t, "while disconnected", msgs[0].Body)
		assert.Equal(t, "tool_started lookup", msgs[1].Body)
		assert.Equal(t, "tool_ended lookup", msgs[2].Body)
		assert.Equal(t, after, msgs[3].TurnId)
		cursor = tab.Msg().Cursor
	}
	assert.NotContains(t, b.history(t, id).String(), "canary")
	require.NoError(t, b.stop())
	for _, tab := range tabs {
		for tab.Receive() {
			require.Empty(t, tab.Msg().Messages)
			require.Equal(t, cursor, tab.Msg().Cursor)
		}
		require.Error(t, tab.Err())
	}
	b = openBrowser(t, p)
	ctx = testwait.Context(t, "the restarted chat's steps")
	msgs = readUntil(t, b.chatStream(t, id, cursor), idle)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "cancelled")
	assert.Equal(t, after, b.prompt(t, id, "one", send, 0))
	b.prompt(t, id, "two", send, 0)
	again := b.session(t, ctx, "two")
	assert.True(t, again.Resumed)
	assert.Equal(t, s.ID, again.ID)
}

func TestWebChatControls(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := testwait.Context(t, "the chat's steps")
	a := b.createChat(t, "first", "global", "").Id
	ticket := b.file(t, &api.NewTicket{Title: "second"})
	other := b.createChat(t, "second", "ticket", ticket).Id
	first := b.prompt(t, a, "work", send, 0)
	s := b.session(t, ctx, "work")
	second := b.prompt(t, other, "work", send, 0)
	require.NotEqual(t, first, second)
	otherSession := b.session(t, ctx, "work")
	st := b.chatStream(t, a, first)
	readUntil(t, st, func(v *pb.FollowChatResponse) bool { return v.Chat.CanSteer })
	_, err := b.UpdateChat(ctx, &pb.UpdateChatRequest{Id: a, Archived: new(true)})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	for _, m := range []*pb.SendPromptRequest{
		{Id: a, RequestId: "wrong", Text: "wrong", Action: steer, TurnId: second},
		{Id: a, RequestId: "wrong", Text: "wrong", Action: send},
	} {
		_, err = b.SendPrompt(ctx, m)
		require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	}
	n := b.prompt(t, a, "focus", steer, first)
	assert.Equal(t, n, b.prompt(t, a, "focus", steer, first))
	r, err := s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.True(t, r.MidTurn)
	assert.Equal(t, "focus", r.Text)
	next := b.prompt(t, a, "later", queue, first)
	assert.Equal(t, next, b.prompt(t, a, "later", queue, first))
	last := b.prompt(t, a, "last", queue, first)
	more := b.prompt(t, a, "also", join, next)
	h := b.history(t, a)
	assert.Equal(t, []int64{next, more, last}, h.Chat.Queued)
	assert.Equal(t, join, h.Messages[len(h.Messages)-1].Action)
	_, err = b.SendPrompt(ctx, &pb.SendPromptRequest{Id: a, RequestId: "later", Text: "later", Action: steer, TurnId: first})
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	r, err = s.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	assert.False(t, r.MidTurn)
	assert.Equal(t, "later also", r.Text)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnStart})
	require.NoError(t, err)
	// A batch's messages are read before its status, so the one that shows
	// the turn running can come before the last of the prompts.
	readUntil(t, st, func(v *pb.FollowChatResponse) bool {
		return v.Chat.TurnId == next && v.Chat.CanSteer && v.Cursor >= more
	})
	assert.Equal(t, []int64{last}, st.Msg().Chat.Queued)
	_, err = b.StopTurn(ctx, &pb.StopTurnRequest{Id: a, TurnId: first})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.StopTurn(ctx, &pb.StopTurnRequest{Id: a, TurnId: next})
	require.NoError(t, err)
	msgs := readUntil(t, st, idle)
	require.Len(t, msgs, 1)
	assert.Equal(t, next, msgs[0].TurnId)
	assert.Contains(t, msgs[0].Body, "cancelled")
	for _, cmd := range []fake.Command{{Cmd: fake.CmdText, Text: "independent"}, {Cmd: fake.CmdTurnEnd, Outcome: "failed"}} {
		_, err = otherSession.Do(ctx, cmd)
		require.NoError(t, err)
	}
	msgs = readUntil(t, b.chatStream(t, other, second), idle)
	require.Len(t, msgs, 2)
	assert.Equal(t, "independent", msgs[0].Body)
	assert.Contains(t, msgs[1].Body, "failed")
	assert.NotContains(t, b.history(t, a).String(), "independent")
}

func TestWebChatIdleRequiresReleasedTurn(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := testwait.Context(t, "the chat's steps")
	id := b.createChat(t, "release", "global", "").Id
	first := b.prompt(t, id, "before", send, 0)
	s := b.session(t, ctx, "before")
	// Hold the interval between the final database commit and runtime release open.
	require.NoError(t, b.d.history.Update(ctx, id, &conversation.Change{Live: new(false)}))
	st := b.chatStream(t, id, first)
	require.True(t, st.Receive())
	require.True(t, st.Msg().Chat.Live)
	require.Zero(t, st.Msg().Chat.TurnId)
	_, err := s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	readUntil(t, st, idle)
	require.Zero(t, b.d.chats.Status(id))
}

func TestWebChatContinuation(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := testwait.Context(t, "the chat's steps")
	id := b.createChat(t, "session", "global", "").Id
	require.NoError(t, b.d.history.Update(ctx, id, &conversation.Change{NativeID: new(fake.MissingID)}))
	first := b.prompt(t, id, "before", send, 0)
	st := b.chatStream(t, id, first)
	msgs := readUntil(t, st, idle)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Body, "Native session unavailable")
	assert.False(t, st.Msg().Chat.NativeResume)
	_, err := b.SendPrompt(ctx, &pb.SendPromptRequest{Id: id, RequestId: "next", Text: "next", Action: send})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	b.prompt(t, id, "explicit", continueChat, 0)
	s := b.session(t, ctx, "before")
	assert.False(t, s.Resumed)
	_, err = s.Do(ctx, fake.Command{Cmd: fake.CmdTurnEnd})
	require.NoError(t, err)
	msgs = readUntil(t, b.chatStream(t, id, st.Msg().Cursor), idle)
	require.Len(t, msgs, 2)
	assert.Equal(t, continueChat, msgs[0].Action)
	assert.Contains(t, msgs[1].Body, "new native session")
}

func TestWebChatBadRequests(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	for _, q := range []*pb.SendPromptRequest{
		{}, {Id: 1, RequestId: "x", Action: queue, Text: "x"}, {Id: 1, RequestId: "x", Action: join, Text: "x"},
		{Id: 1, RequestId: "x", Action: join, TurnId: 1, Text: "x", Artifacts: []*pb.ArtifactRef{{RevisionId: "1fd9a5a5-5a0c-4a0c-9a3b-0f2b6f1f5a11"}}}, {Id: 1, RequestId: "x", Action: send, TurnId: 1, Text: "x"},
		{Id: 1, RequestId: "x", Action: send, Text: " "}, {Id: 1, RequestId: "x", Action: send, Text: "x", Artifacts: []*pb.ArtifactRef{{RevisionId: "untrusted"}}},
	} {
		_, err := b.SendPrompt(ctx, q)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
	_, err := b.UpdateChat(ctx, &pb.UpdateChatRequest{})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.StopTurn(ctx, &pb.StopTurnRequest{})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.GetChat(ctx, &pb.GetChatRequest{})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.GetChat(ctx, &pb.GetChatRequest{Id: 1})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestWebChatRetryAfterCheckoutDisappears(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	dir := b.d.live.Current().Repos[0].Path
	_, err := gitxtest.New(t).Run(ctx, dir, "init")
	require.NoError(t, err)
	original := b.createChat(t, "retry", "repository", "demo")
	require.NoError(t, os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, ".offline")))
	_, err = b.CreateChat(ctx, &pb.CreateChatRequest{RequestId: "fresh", Scope: original.Scope, Title: "fresh"})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, original.Id, b.createChat(t, "retry", "repository", "demo").Id)
}

func TestWebChatSavedWorkspace(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	ctx := t.Context()
	ticket := b.file(t, &api.NewTicket{Title: "saved", Repos: []string{"demo"}})
	root := b.d.live.Current().WorkspaceDir
	dir := filepath.Join(root, worktree.DirName(ident.TicketID(ticket), "demo"))
	c, err := b.d.history.Create(ctx, &conversation.New{
		Title: "old", Scope: conversation.Scope{Kind: conversation.Ticket, Target: ticket},
		Settings: conversation.Settings{Harness: "retired", Directory: dir},
	})
	require.NoError(t, err)
	_, _, err = b.d.history.Append(ctx, c.ID, &conversation.Send{Role: "assistant", Body: "saved reply", RequestID: "old"})
	require.NoError(t, err)
	page := b.history(t, c.ID)
	assert.NotContains(t, page.String(), root)
	assert.Equal(t, "demo", page.Chat.Settings.Repository)
	assert.True(t, page.Chat.Settings.TicketWorktree)
	assert.Equal(t, "retired", page.Chat.Settings.Harness)
	require.Len(t, page.Messages, 1)
	assert.Equal(t, "saved reply", page.Messages[0].Body)
	// An unmapped absolute directory cannot be offered to the browser.
	require.NoError(t, b.d.history.Update(ctx, c.ID, &conversation.Change{Settings: &conversation.Settings{Harness: "retired", Directory: filepath.Join(root, "unmapped")}}))
	page = b.history(t, c.ID)
	assert.True(t, page.Chat.WorkspaceUnavailable)
	assert.Empty(t, page.Chat.Settings.Repository)
	assert.NotContains(t, page.String(), root)
}
