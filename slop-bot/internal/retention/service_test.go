package retention_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/transcript"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type system struct {
	*fixture
	service *retention.Service
	chatsDB *conversation.Service
}

func systemFor(t *testing.T) *system {
	f := setup(t)
	x := &system{fixture: f, chatsDB: f.chats()}
	x.start()
	return x
}

func (x *system) start() {
	m, err := artifact.Open(x.t.Context(), &artifact.Options{Paths: x.p, Clock: x.clk, Agents: x.st.Agents, Logger: slog.New(slog.DiscardHandler), MaxBytes: 128, TotalBytes: 256})
	require.NoError(x.t, err)
	x.t.Cleanup(func() { _ = m.Close() })
	x.service = &retention.Service{Config: x.cfg, Clock: x.clk, Paths: x.p, Media: m, Changed: x.chatsDB.Changes.Notify}
}

func (x *system) handled() {
	var seq int64
	ctx := x.t.Context()
	require.NoError(x.t, sqlitex.ReadFile(ctx, x.p.TicketsDB(), func(ctx context.Context, q sqlitex.Q) error {
		return q.NewRaw("SELECT max(seq) FROM events").Scan(ctx, &seq)
	}))
	require.NoError(x.t, x.st.Cursors.Set(ctx, "local", fmt.Sprintf("%020d", seq)))
}

func (x *system) plan(scope retention.Scope) *retention.Report {
	x.t.Helper()
	r, err := x.service.Preview(x.t.Context(), scope)
	require.NoError(x.t, err)
	return r
}

var expired = retention.Scope{Kind: retention.Expired}

func TestExpiryAndManualConsent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	x := systemFor(t)
	id := x.create()
	a := x.agent(id)
	_, err := x.sys.Comment(ctx, ident.UserPrincipal(), id, "comment")
	require.NoError(t, err)
	msg, _, err := x.st.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "one", Agent: a, Body: "message"}, 0)
	require.NoError(t, err)
	require.NoError(t, x.st.Messages.MarkDelivered(ctx, msg, state.DeliveryTurn))
	d := &state.Decision{RequestID: "two", AgentID: string(a), Digest: []byte("a")}
	_, err = x.st.Messages.BeginDecision(ctx, d)
	require.NoError(t, err)
	require.NoError(t, x.st.Messages.FinishDecision(ctx, d, true))
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: x.p.TranscriptsDir(), Index: x.st.Transcripts, Clock: x.clk, Retain: 120 * day})
	require.NoError(t, err)
	require.NoError(t, archive.Keep(ctx, a, id, []transcript.Entry{{Kind: transcript.User, Text: "test"}}))
	c := x.chat(x.chatsDB, conversation.Ticket, string(id))
	file, err := x.service.Media.Add(ctx, ident.AgentPrincipal(a, id), upload())
	require.NoError(t, err)
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	scope := retention.Scope{Kind: retention.Ticket, ID: string(id)}
	require.Equal(t, "waiting for scheduler", x.plan(scope).Groups[0].Hold)
	x.handled()
	before := x.preview()
	p := x.plan(scope)
	require.True(t, p.Early)
	require.EqualValues(t, 1, p.Groups[0].Records["decisions"])
	require.Equal(t, x.clk.Now().Add(120*day), p.Groups[0].Deadline)
	require.ErrorIs(t, x.service.Confirm(ctx, p.Token, retention.Purge, false), retention.ErrEarly)
	require.ErrorIs(t, x.service.Confirm(ctx, p.Token, retention.Purge, true), retention.ErrStale)
	require.ErrorIs(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Enable, true), retention.ErrInvalid)
	require.Equal(t, before, x.preview())
	p = x.plan(scope)
	x.move(id, tickets.StatusOpen)
	require.ErrorIs(t, x.service.Confirm(ctx, p.Token, retention.Purge, true), retention.ErrStale)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	seq, err := x.st.Events.Append(ctx, &state.NewEvent{Agent: a, Type: "done"})
	require.NoError(t, err)
	require.NoError(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, true))
	require.Empty(t, x.preview().Tickets)
	_, err = x.sys.Get(ctx, id)
	assert.ErrorIs(t, err, tickets.ErrNotFound)
	_, err = x.st.Agents.Get(ctx, a)
	assert.ErrorIs(t, err, state.ErrNotFound)
	_, err = x.chatsDB.Get(ctx, c)
	assert.ErrorIs(t, err, conversation.ErrMissing)
	_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), file.ID)
	assert.ErrorIs(t, err, artifact.ErrMissing)
	assert.NoFileExists(t, filepath.Join(x.p.TranscriptsDir(), string(a)+".jsonl"))
	_, err = x.chatsDB.Create(ctx, &conversation.New{Scope: conversation.Scope{Kind: conversation.Ticket, Target: string(id)}, Title: "late", Settings: conversation.Settings{Harness: "fake"}})
	assert.ErrorContains(t, err, "ticket expired")
	_, err = x.st.Messages.BeginDecision(ctx, d)
	assert.ErrorIs(t, err, state.ErrConflict)
	_, err = x.st.Events.Append(ctx, &state.NewEvent{Agent: a, Type: "late"})
	assert.Error(t, err)
	latest, err := x.st.Events.Latest(ctx)
	require.NoError(t, err)
	assert.Equal(t, seq, latest)
	cursor, _, err := x.st.Cursors.Get(ctx, "local")
	require.NoError(t, err)
	require.NoError(t, x.sys.Start(ctx, tickets.Cursor(cursor)))
	require.NoError(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, true))
	assert.NotEqual(t, id, x.create())
}

func upload() *artifact.Upload {
	return &artifact.Upload{Title: "item", Body: strings.NewReader("test"), Size: 4}
}

func TestOptInAndSharedReferences(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	x := systemFor(t)
	id := x.create()
	a := x.agent(id)
	rev, err := x.service.Media.Add(ctx, ident.AgentPrincipal(a, id), upload())
	require.NoError(t, err)
	private, err := x.service.Media.Attach(ctx, ident.UserPrincipal(), upload())
	require.NoError(t, err)
	msg, _, err := x.st.Messages.QueueUserMessage(ctx, &state.UserMessage{RequestID: "mail", Agent: a, Files: []conversation.ArtifactRef{{RevisionID: private.ID}}}, 0)
	require.NoError(t, err)
	require.NoError(t, x.st.Messages.MarkDelivered(ctx, msg, state.DeliveryTurn))
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	x.clk.Advance(90 * day)
	require.NoError(t, x.service.Sweep(ctx))
	require.True(t, x.preview().Tickets[0].Eligible)
	r := x.plan(expired)
	assert.False(t, r.Automatic)
	create := &conversation.New{RequestID: "create", Fingerprint: "data", Scope: conversation.Scope{Kind: conversation.Global}, Title: "keep", Settings: conversation.Settings{Harness: "fake"}}
	chat, err := x.chatsDB.Create(ctx, create)
	require.NoError(t, err)
	send := &conversation.Send{RequestID: "send", Role: "user", Artifacts: []conversation.ArtifactRef{{RevisionID: rev.ID, Ticket: string(id)}, {RevisionID: private.ID}}}
	_, _, err = x.chatsDB.Append(ctx, chat.ID, send)
	require.NoError(t, err)
	require.ErrorIs(t, x.service.Confirm(ctx, r.Token, retention.Purge, false), retention.ErrStale)
	require.NoError(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Enable, false))
	require.True(t, x.plan(expired).Automatic)
	x.clk.Advance(90*day - time.Nanosecond)
	require.NoError(t, x.service.Sweep(ctx))
	require.False(t, x.preview().Tickets[0].Eligible)
	x.clk.Advance(time.Nanosecond)
	require.NoError(t, x.chatsDB.Update(ctx, chat.ID, &conversation.Change{Pinned: new(true)}))
	require.NoError(t, x.service.Sweep(ctx))
	require.False(t, x.preview().Uploads[0].Eligible)
	require.NoError(t, x.chatsDB.Update(ctx, chat.ID, &conversation.Change{Pinned: new(false)}))
	require.NoError(t, x.service.Media.Close())
	x.start()
	require.NoError(t, x.service.Sweep(ctx))
	require.NoError(t, x.service.Sweep(ctx))
	require.Empty(t, x.plan(expired).Groups)
	_, err = x.chatsDB.Create(ctx, create)
	require.ErrorIs(t, err, conversation.ErrConflict)
	next := x.chat(x.chatsDB, conversation.Global, "")
	_, _, err = x.chatsDB.Append(ctx, next, send)
	require.ErrorContains(t, err, "attachment expired")
	require.NoError(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Disable, false))
	assert.False(t, x.plan(expired).Automatic)
}

func TestManualScopesAndForever(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	a := x.agent(id)
	archive, err := store.NewArchive(&store.ArchiveOptions{Dir: x.p.TranscriptsDir(), Index: x.st.Transcripts, Clock: x.clk})
	require.NoError(t, err)
	require.NoError(t, archive.Keep(ctx, a, id, []transcript.Entry{{Kind: transcript.User, Text: "private"}}))
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	c := x.chat(x.chatsDB, conversation.Ticket, string(id))
	x.chat(x.chatsDB, conversation.Repository, "demo")
	x.clk.Advance(14 * day)
	age := retention.Scope{Kind: retention.Age, Days: 14}
	r := x.plan(age)
	require.Equal(t, "indefinite", r.Groups[0].Hold)
	require.True(t, r.Early)
	require.NoError(t, x.service.Confirm(ctx, r.Token, retention.Purge, true))
	require.Empty(t, x.preview().Standalone)
	require.NoError(t, os.Remove(filepath.Join(x.p.TranscriptsDir(), string(a)+".jsonl")))
	require.NoError(t, x.st.Transcripts.Remove(ctx, filepath.Join(x.p.TranscriptsDir(), string(a)+".jsonl")))
	scope := retention.Scope{Kind: retention.Chat, ID: fmt.Sprint(c)}
	x.cfg.Retention.Messages = 0
	require.False(t, x.plan(scope).Groups[0].Eligible)
	x.cfg.Retention.Messages = x.cfg.Retention.Default
	require.NoError(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, true))
	require.Len(t, x.preview().Tickets, 1)
	_, err = x.chatsDB.Get(ctx, c)
	require.ErrorIs(t, err, conversation.ErrMissing)
	for _, bad := range []retention.Scope{{}, {Kind: retention.Age}, {Kind: retention.Age, Days: 12345678}, {Kind: retention.Ticket, ID: "0"}, {Kind: retention.Chat, ID: "1", Days: 1}} {
		_, err = x.service.Preview(ctx, bad)
		require.ErrorIs(t, err, retention.ErrInvalid)
	}
	token := x.plan(expired).Token
	x.clk.Advance(10 * time.Minute)
	require.ErrorIs(t, x.service.Confirm(ctx, token, retention.Enable, false), retention.ErrStale)
}

func TestConcurrentLastReferenceOrPurge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	x := systemFor(t)
	file, err := x.service.Media.Attach(ctx, ident.UserPrincipal(), upload())
	require.NoError(t, err)
	first := x.chat(x.chatsDB, conversation.Global, "")
	other := x.chat(x.chatsDB, conversation.Global, "")
	send := &conversation.Send{RequestID: "shared", Role: "user", Artifacts: []conversation.ArtifactRef{{RevisionID: file.ID}}}
	_, _, err = x.chatsDB.Append(ctx, first, send)
	require.NoError(t, err)
	scope := retention.Scope{Kind: retention.Chat, ID: fmt.Sprint(first)}
	plan := x.plan(scope)
	require.Len(t, plan.Groups, 2)
	require.True(t, plan.Groups[1].Eligible)
	start := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		<-start
		_, _, err := x.chatsDB.Append(ctx, other, send)
		result <- err
	}()
	close(start)
	purge := x.service.Confirm(ctx, plan.Token, retention.Purge, true)
	appendErr := <-result
	_, lookup := x.service.Media.Show(ctx, ident.UserPrincipal(), file.ID)
	if appendErr == nil {
		require.ErrorIs(t, purge, retention.ErrStale)
		require.NoError(t, lookup)
		require.NoError(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, true))
		_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), file.ID)
		require.NoError(t, err)
	} else {
		require.ErrorContains(t, appendErr, "attachment expired")
		require.NoError(t, purge)
		require.ErrorIs(t, lookup, artifact.ErrMissing)
	}
}

func TestManualAgeHonoursIndependentEventWindow(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	_, err := x.st.Events.Append(ctx, &state.NewEvent{Type: "old"})
	require.NoError(t, err)
	x.clk.Advance(day)
	_, err = x.st.Events.Append(ctx, &state.NewEvent{Type: "new"})
	require.NoError(t, err)
	scope := retention.Scope{Kind: retention.Age, Days: 1}
	keep := x.cfg.Retention.Events
	x.cfg.Retention.Events = 0
	assert.Equal(t, "indefinite", x.plan(scope).Groups[0].Hold)
	x.cfg.Retention.Events = keep
	require.ErrorIs(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, false), retention.ErrEarly)
	require.NoError(t, x.service.Confirm(ctx, x.plan(scope).Token, retention.Purge, true))
	events, err := x.st.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, state.EventType("new"), events[0].Type)
}

func TestWorkerFinishingAfterStateTransition(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	a := x.agent(id)
	x.end(a, state.StateDone)
	x.move(id, tickets.StatusCancelled)
	x.handled()
	c := x.chat(x.chatsDB, conversation.Ticket, string(id))
	chat := retention.Scope{Kind: retention.Chat, ID: fmt.Sprint(c)}
	before := x.plan(chat)
	x.service.ActiveTickets = func() []string { return []string{string(id)} }
	require.ErrorIs(t, x.service.Confirm(ctx, before.Token, retention.Purge, true), retention.ErrStale)
	x.clk.Advance(90 * day)
	require.Equal(t, "worker still running", x.plan(chat).Groups[0].Hold)
	require.Equal(t, "worker still running", x.plan(expired).Groups[0].Hold)
	x.service.ActiveTickets = func() []string { return nil }
	require.True(t, x.plan(expired).Groups[0].Eligible)
}

func TestAnImageOnATicketExpiresWithIt(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	image, err := x.service.Media.AttachToTicket(ctx, ident.UserPrincipal(), id, upload())
	require.NoError(t, err)
	_, err = x.service.Media.AttachToTicket(ctx, ident.UserPrincipal(), id, upload())
	require.NoError(t, err)
	assert.Empty(t, x.preview().Unresolved)
	x.clk.Advance(400 * day)
	r := x.plan(expired)
	assert.False(t, r.Groups[0].Eligible, "its ticket is still open")
	x.move(id, tickets.StatusCancelled)
	x.handled()
	x.clk.Advance(400 * day)
	r = x.plan(expired)
	require.Len(t, r.Groups, 1, "it isn't a group of its own")
	assert.EqualValues(t, 2, r.Groups[0].Records["attachments"])
	assert.EqualValues(t, 8, r.Groups[0].Records["bytes"], "the size of each file")
	require.NoError(t, x.service.Confirm(ctx, r.Token, retention.Purge, false))
	_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), image.ID)
	require.ErrorIs(t, err, artifact.ErrMissing)
	_, err = x.service.Media.AttachToTicket(ctx, ident.UserPrincipal(), id, upload())
	require.ErrorContains(t, err, "ticket expired")
}

// closed is a cancelled ticket the scheduler has seen, past its window.
func (x *system) closed(id ident.TicketID) {
	x.t.Helper()
	x.move(id, tickets.StatusCancelled)
	x.handled()
	x.clk.Advance(90 * day)
}

func TestAPurgeTakesTheTicketsWorkRecords(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id, other := x.create(), x.create()
	for _, tk := range []ident.TicketID{id, other} {
		require.NoError(t, x.st.TicketBranches.Record(ctx, tk, "app", "private-"+string(tk), state.HowCut))
	}
	x.closed(id)
	r := x.plan(expired)
	require.EqualValues(t, 1, r.Groups[0].Records["branches"], "the preview shows what goes")
	require.NoError(t, x.service.Confirm(ctx, r.Token, retention.Purge, false))
	got, err := x.st.TicketBranches.ForTickets(ctx, []ident.TicketID{id, other})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, other, got[0].Ticket)
	require.ErrorContains(t, x.st.TicketBranches.Record(ctx, id, "app", "late", state.HowCut), "owner expired")
}

// A workflow change still owed is work, however old: deleting it would lose
// a step that the ticket system may already have taken.
func TestAPendingWorkflowChangeHoldsItsTicket(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	id := x.create()
	require.NoError(t, x.st.WorkflowJournal.Put(ctx, &state.WorkflowJournalEntry{RequestID: "r", TicketID: id, Principal: "{}", Change: "{}"}))
	x.closed(id)
	r := x.plan(expired)
	require.Equal(t, "pending workflow change", r.Groups[0].Hold)
	require.NoError(t, x.service.Confirm(ctx, r.Token, retention.Purge, true))
	_, err := x.st.WorkflowJournal.Get(ctx, "r")
	require.NoError(t, err)
	require.NoError(t, x.st.WorkflowJournal.Delete(ctx, "r"))
	assert.True(t, x.plan(expired).Groups[0].Eligible)
}

// A task its epic's lead worked has rows that name the lead: purging the
// epic would take them from a task that is still kept.
func TestATicketKeepsTheTicketOfAnAgentItNames(t *testing.T) {
	t.Parallel()
	for name, link := range map[string]func(x *system, task ident.TicketID, lead ident.AgentID) error{
		"session": func(x *system, task ident.TicketID, lead ident.AgentID) error {
			return x.st.WorkflowSessions.Add(t.Context(), lead, task, "dev")
		},
		"review base": func(x *system, task ident.TicketID, lead ident.AgentID) error {
			return x.st.ReviewBases.Save(t.Context(), task, lead, map[string]string{"app": "abc"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := systemFor(t)
			epic, task := x.create(), x.create()
			lead := x.agent(epic)
			x.end(lead, state.StateDone)
			require.NoError(t, link(x, task, lead))
			x.closed(epic)
			require.Equal(t, "referenced by "+string(task), x.plan(expired).Groups[0].Hold)
			x.closed(task)
			for _, g := range x.plan(expired).Groups {
				assert.True(t, g.Eligible, g.Hold)
			}
		})
	}
}

func TestAPurgedTicketsIssueShare(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		system string
		kept   bool
	}{
		"the sharing pass will come": {system: config.TicketingLocal, kept: true},
		"none will":                  {system: config.TicketingGitHub},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := systemFor(t)
			ctx := t.Context()
			id := x.create()
			require.NoError(t, x.st.IssueShares.Put(ctx, &state.IssueShare{Ticket: id, Project: "o/app", Issue: 3, Title: "private", Body: "private"}))
			x.closed(id)
			if c.system == config.TicketingGitHub {
				// The GitHub system keeps its tickets in a file of the same kind.
				require.NoError(t, x.sys.Close())
				require.NoError(t, os.Rename(x.p.TicketsDB(), x.p.GitHubDB()))
			}
			x.cfg.Ticketing.System = c.system
			require.NoError(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false))
			got, err := x.st.IssueShares.Find(ctx, id)
			require.NoError(t, err)
			if !c.kept {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, 3, got.Issue)
			assert.Empty(t, got.Title+got.Body)
			assert.Empty(t, x.preview().Tickets, "what is left isn't a ticket's")
		})
	}
}

func TestAChatPurgeLeavesUploadsNoSelectedChatReferences(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	ctx := t.Context()
	unreferenced, err := x.service.Media.Attach(ctx, ident.UserPrincipal(), upload())
	require.NoError(t, err)
	mine, err := x.service.Media.Attach(ctx, ident.UserPrincipal(), upload())
	require.NoError(t, err)
	c := x.chat(x.chatsDB, conversation.Global, "")
	_, _, err = x.chatsDB.Append(ctx, c, &conversation.Send{RequestID: "send", Role: "user", Artifacts: []conversation.ArtifactRef{{RevisionID: mine.ID}}})
	require.NoError(t, err)
	x.clk.Advance(100 * day)
	r := x.plan(retention.Scope{Kind: retention.Chat, ID: fmt.Sprint(c)})
	require.Len(t, r.Groups, 2, "the chat and its own upload")
	for _, g := range r.Groups {
		assert.True(t, g.Eligible, g.ID)
	}
	require.NoError(t, x.service.Confirm(ctx, r.Token, retention.Purge, false))
	_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), mine.ID)
	require.ErrorIs(t, err, artifact.ErrMissing)
	_, err = x.service.Media.Show(ctx, ident.UserPrincipal(), unreferenced.ID)
	assert.NoError(t, err)
}

func TestPurgingAnArchiveThatIsAlreadyGoneStillFinishes(t *testing.T) {
	t.Parallel()
	for name, present := range map[string]bool{"file kept": true, "file already gone": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := systemFor(t)
			ctx := t.Context()
			id := x.create()
			a := x.agent(id)
			x.end(a, state.StateDone)
			path := filepath.Join(x.p.TranscriptsDir(), string(a)+".jsonl")
			if present {
				require.NoError(t, os.MkdirAll(x.p.TranscriptsDir(), 0700))
				require.NoError(t, os.WriteFile(path, []byte("{}"), 0600))
			}
			require.NoError(t, x.st.Transcripts.Add(ctx, &state.NewTranscript{Agent: a, Ticket: id, Path: path, RetainUntil: x.clk.Now()}))
			x.closed(id)
			require.NoError(t, x.service.Confirm(ctx, x.plan(expired).Token, retention.Purge, false))
			assert.NoFileExists(t, path)
			var pending int
			require.NoError(t, sqlitex.ReadFile(ctx, x.p.StateDB(), func(ctx context.Context, q sqlitex.Q) error {
				return q.NewRaw("SELECT count(*) FROM settings WHERE key='retention.pending'").Scan(ctx, &pending)
			}))
			assert.Zero(t, pending, "the journal is cleared once its files are collected")
		})
	}
}

func TestADisabledSweepOpensNoStoreForWriting(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s := &retention.Service{Config: f.cfg, Clock: f.clk, Paths: f.p}
	require.NoError(t, s.Sweep(t.Context()))
	assert.NoFileExists(t, f.p.ConversationsDB())
	assert.NoFileExists(t, f.p.ArtifactsDB())
}

func TestPreviewsKeptForConfirmation(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	first := x.plan(expired).Token
	for range 31 {
		x.plan(expired)
	}
	require.NoError(t, x.service.Confirm(t.Context(), first, retention.Enable, false), "the 32nd most recent preview is still good")
}

func TestAStalePreviewIsRefusedAsIs(t *testing.T) {
	t.Parallel()
	x := systemFor(t)
	id := x.create()
	x.closed(id)
	p := x.plan(expired)
	x.move(id, tickets.StatusOpen)
	err := x.service.Confirm(t.Context(), p.Token, retention.Purge, true)
	require.ErrorIs(t, err, retention.ErrStale)
	assert.EqualError(t, err, retention.ErrStale.Error(), "no store is blamed for it")
}
