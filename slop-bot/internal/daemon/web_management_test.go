package daemon

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (b *browser) detail(t *testing.T, id string) *pb.GetTicketResponse {
	t.Helper()
	resp, err := b.GetTicket(t.Context(), &pb.GetTicketRequest{Id: id})
	require.NoError(t, err)
	return resp
}

func TestWebRetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	b := openBrowser(t, p)
	first := b.file(t, &api.NewTicket{Title: "dependency"})
	in := &pb.CreateTicketRequest{RequestId: "create", Title: "review", Body: "details", Status: "open", Repos: []string{"demo"}, Spec: &pb.Spec{Harness: "codex", Model: "sample", Effort: "high"}, AutoMerge: true, Background: true, BlockedOn: []string{first}, Assign: true}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			out, err := b.CreateTicket(ctx, in)
			if assert.NoError(t, err) {
				assert.Equal(t, "2", out.Id)
			}
		})
	}
	wg.Wait()
	comment := &pb.CommentTicketRequest{RequestId: "comment", Id: "2", Body: "notes"}
	posted, err := b.CommentTicket(ctx, comment)
	require.NoError(t, err)
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	out, err := b.CreateTicket(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "2", out.Id)
	retry, err := b.CommentTicket(ctx, comment)
	require.NoError(t, err)
	assert.Equal(t, posted.Id, retry.Id)
	in.Title = "different"
	_, err = b.CreateTicket(ctx, in)
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Len(t, b.dashboard(t).Queue, 2)
	cli, err := control.Call(ctx, b.cli, api.GetTicketRoute, &api.None{}, control.Params("2"))
	require.NoError(t, err)
	assert.True(t, cli.AutoMerge && cli.Background)
	assert.Equal(t, "review", cli.Title)
	assert.Equal(t, "sample", cli.Agent.Model)
	assert.Equal(t, "high", cli.Agent.Effort)
	assert.NotEmpty(t, cli.Assignee)
	require.Len(t, cli.BlockedBy, 1)
	assert.Equal(t, first, cli.BlockedBy[0].ID)
	count := 0
	for _, c := range cli.Comments {
		if c.Body == "notes" {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

func TestWebEdits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	first := b.file(t, &api.NewTicket{Title: "one"})
	id := b.file(t, &api.NewTicket{Title: "two"})
	version := b.detail(t, id).Ticket.Version
	require.NotEmpty(t, version)
	request := &pb.EditTicketRequest{Id: id, Version: version, Title: new("edited"), Body: new("details"), Status: new("open"), Repos: &pb.Repositories{Names: []string{"demo"}}, Spec: &pb.Spec{Harness: "codex"}, AutoMerge: new(true), Background: new(true), Needs: &pb.Needs{Labels: []string{"gpu"}}}
	_, err := b.EditTicket(ctx, request)
	require.NoError(t, err)
	detail := b.detail(t, id)
	assert.Equal(t, "edited", detail.Ticket.Title)
	assert.Equal(t, "details", detail.Body)
	assert.Equal(t, "open", detail.Ticket.Status)
	assert.Equal(t, "codex", detail.Ticket.Spec.Harness)
	assert.True(t, detail.Ticket.AutoMerge && detail.Ticket.Background)
	assert.Equal(t, []string{"gpu"}, detail.Ticket.Needs)
	_, err = b.AssignTicket(ctx, &pb.AssignTicketRequest{Id: id, Version: version, Assignee: "other"})
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	_, err = b.AssignTicket(ctx, &pb.AssignTicketRequest{Id: id, Version: detail.Ticket.Version, Assignee: "other"})
	require.NoError(t, err)
	assert.Equal(t, "other", b.detail(t, id).Ticket.Assignee)
	request.Version = b.detail(t, id).Ticket.Version
	_, err = control.Call(ctx, b.cli, api.UpdateTicketRoute, &api.TicketChange{Title: new("CLI")}, control.Params(id))
	require.NoError(t, err)
	_, err = b.EditTicket(ctx, request)
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Equal(t, "CLI", b.detail(t, id).Ticket.Title)
	edge := &pb.ChangeBlockerRequest{Id: id, Blocker: first}
	_, err = b.ChangeBlocker(ctx, edge)
	require.NoError(t, err)
	_, err = b.ChangeBlocker(ctx, &pb.ChangeBlockerRequest{Id: first, Blocker: id})
	require.ErrorContains(t, err, "cycle")
	edge.Remove = true
	_, err = b.ChangeBlocker(ctx, edge)
	require.NoError(t, err)
	assert.Empty(t, b.detail(t, id).AllBlockers)
}

func TestWebCancelsAPrerequisiteWithAChoice(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]bool{"workflow=off": false, "workflow=on": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			b := browserWith(t, testPaths(t), func(d *Daemon, _ *fake.Controller) *registry.Driver {
				d.opts.Config.Workflow.Enabled = on
				return nil
			})
			before, instead := b.file(t, &api.NewTicket{Title: "prerequisite"}), b.file(t, &api.NewTicket{Title: "instead"})
			waiting := b.file(t, &api.NewTicket{Title: "waits", BlockedOn: []string{before}})
			cancel := func(id string, d *pb.DependentsDecision) error {
				_, err := b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: b.detail(t, id).Ticket.Version, Status: new("cancelled"), Dependents: d})
				return err
			}
			blockers := func() []string {
				var out []string
				for _, r := range b.detail(t, waiting).AllBlockers {
					out = append(out, r.Id)
				}
				return out
			}

			err := cancel(before, nil)
			assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
			require.ErrorContains(t, err, "#"+waiting+" waits on #"+before)
			// Decided for a ticket the page wasn't showing.
			require.ErrorContains(t, cancel(before, &pb.DependentsDecision{Choice: "unblock", Expect: []string{instead}}), "#"+waiting)
			assert.NotEqual(t, "cancelled", b.detail(t, before).Ticket.Status)

			require.NoError(t, cancel(before, &pb.DependentsDecision{Choice: "keep_blocked", Expect: []string{waiting}}))
			assert.Equal(t, []string{before}, blockers())
			items := b.dashboard(t).Attention.Items
			require.Len(t, items, 1)
			assert.Equal(t, "cancelled_blocker", items[0].Kind)
			assert.Equal(t, before, items[0].Ticket)
			assert.Equal(t, "prerequisite", items[0].Text)
			assert.Equal(t, []string{waiting}, items[0].Dependents)

			// Settled from there, the ticket cancelled already.
			require.NoError(t, cancel(before, &pb.DependentsDecision{Choice: "replace", ReplaceWith: instead, Expect: []string{waiting}}))
			assert.Equal(t, []string{instead}, blockers())
			assert.Empty(t, b.dashboard(t).Attention.Items)
		})
	}
}

func TestWebPutsAFilingOff(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	own := b.file(t, &api.NewTicket{Title: "the user's own"})
	filed, err := b.d.tickets.Create(ctx, ident.AgentPrincipal("a1", ident.TicketID(own)), &tickets.NewTicket{Title: "follow-up"})
	require.NoError(t, err)
	id := string(filed.ID)
	putOff := func(id string, off *pb.PutOff) error {
		_, err := b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: b.detail(t, id).Ticket.Version, PutOff: off})
		return err
	}
	before := b.dashboard(t).Attention.Count
	require.NoError(t, putOff(id, &pb.PutOff{On: true, Reason: "after the release"}))
	dash := b.dashboard(t)
	assert.Equal(t, before-1, dash.Attention.Count)
	require.Len(t, dash.Attention.PutOff, 1)
	assert.Equal(t, "put_off", dash.Attention.PutOff[0].Kind)
	assert.Equal(t, id, dash.Attention.PutOff[0].Ticket)
	ticket := b.detail(t, id).Ticket
	assert.True(t, ticket.PutOff)
	assert.Equal(t, "after the release", ticket.PutOffReason)

	require.NoError(t, putOff(id, &pb.PutOff{}))
	assert.False(t, b.detail(t, id).Ticket.PutOff)
	assert.Equal(t, before, b.dashboard(t).Attention.Count)

	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(putOff(own, &pb.PutOff{On: true})), "not an agent's filing")
}

func TestWebRefusals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	_, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "bad", Title: "example", Spec: &pb.Spec{Harness: "canary"}})
	require.ErrorContains(t, err, "unavailable")
	assert.NotContains(t, err.Error(), "canary")
	_, err = b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "bad", Title: "example", Spec: &pb.Spec{Harness: "canary"}})
	require.ErrorContains(t, err, "unconfirmed")
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	_, err = b.CreateTicket(ctx, &pb.CreateTicketRequest{Title: "no key"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = b.CommentTicket(ctx, &pb.CommentTicketRequest{RequestId: "missing", Id: "missing", Body: "notes"})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: "missing", Version: "1", Status: new("open")})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = b.MoveTicket(ctx, &pb.MoveTicketRequest{Id: "missing"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	id := b.file(t, &api.NewTicket{Title: "test"})
	_, err = b.AssignTicket(ctx, &pb.AssignTicketRequest{Id: id, Assignee: "me"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = control.Call(ctx, b.cli, api.UpdateTicketRoute, &api.TicketChange{Status: new("discussion")}, control.Params(id))
	require.NoError(t, err)
	d := b.detail(t, id)
	assert.Empty(t, d.Transitions)
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Status: new("open")})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "absent"}})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "claude-code", Effort: "absent"}})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Equal(t, "discussion", b.detail(t, id).Ticket.Status)
}

func TestWebConcurrency(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	current := func() *pb.ConcurrencySetting {
		settings := b.dashboard(t).Concurrency
		require.Len(t, settings, 3)
		require.Equal(t, config.KeyMaxActive, settings[0].Key)
		return settings[0]
	}
	before := current()
	change := &pb.ChangeConcurrencyRequest{Expected: before, Value: new(int32(2))}
	_, err := b.ChangeConcurrency(ctx, change)
	require.NoError(t, err)
	assert.Equal(t, "override", current().Source)
	_, err = control.Call(ctx, b.cli, api.SetConcurrencyRoute, &api.ConcurrencySet{Set: map[string]int{config.KeyMaxActive: 3}})
	require.NoError(t, err)
	_, err = b.ChangeConcurrency(ctx, change)
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	assert.Equal(t, "3", current().Value)
	change.Expected = current()
	change.Value = nil
	_, err = b.ChangeConcurrency(ctx, change)
	require.NoError(t, err)
	assert.Equal(t, before.Value, current().Value)
	_, err = b.ChangeConcurrency(ctx, &pb.ChangeConcurrencyRequest{Expected: &pb.ConcurrencySetting{Key: "private"}})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWebHandover(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	b := openBrowser(t, p)
	require.NoError(t, b.d.state.Settings.SetHarnessLimit(t.Context(), &state.HarnessLimit{Harness: "codex", UsedPercent: 100, ReportedAt: b.d.opts.Clock.Now()}))
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	ctx := testwait.Context(t, "the handover's steps")
	require.True(t, b.dashboard(t).Limits[0].Held)
	id := b.file(t, &api.NewTicket{Title: "running", Status: "preparing", Assign: true})
	session, err := b.ctl.Next(ctx)
	require.NoError(t, err)
	_, err = session.Await(ctx, fake.RepUser)
	require.NoError(t, err)
	d := b.detail(t, id)
	require.Len(t, d.Agents, 1)
	_, err = b.EditTicket(ctx, &pb.EditTicketRequest{Id: id, Version: d.Ticket.Version, Spec: &pb.Spec{Harness: "codex"}})
	require.ErrorContains(t, err, "handover")
	move := &pb.MoveTicketRequest{Id: id, Version: d.Ticket.Version, Agent: "stale", Spec: &pb.Spec{Harness: "codex"}}
	_, err = b.MoveTicket(ctx, move)
	require.ErrorContains(t, err, "cannot hand over")
	move.Agent = d.Agents[0].Id
	// The session has its brief before the agent's start settles, and until
	// then a move is refused.
	for {
		_, err = b.MoveTicket(ctx, move)
		if err == nil || !strings.Contains(err.Error(), "cannot hand over") {
			break
		}
	}
	require.ErrorContains(t, err, "Plan limits")
	move.Spec = &pb.Spec{Harness: "claude-code", Model: "replacement"}
	move.Version = "stale"
	_, err = b.MoveTicket(ctx, move)
	require.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	move.Version = d.Ticket.Version
	_, err = b.MoveTicket(ctx, move)
	require.NoError(t, err)
	assert.Equal(t, "replacement", b.detail(t, id).Ticket.Spec.Model)
}

func TestWebDeletionSafety(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := openBrowser(t, testPaths(t))
	current := func() *pb.DeletionSetting {
		got := b.dashboard(t).Deletion
		require.Len(t, got, 2)
		require.Equal(t, config.KeySafeLinkedDeletion, got[0].Key)
		assert.Equal(t, config.KeySafeGitHubDeletion, got[1].Key)
		return got[0]
	}
	before := current()
	assert.True(t, before.On)
	assert.Equal(t, "default", before.Source)
	change := &pb.ChangeDeletionSafetyRequest{Expected: before, On: new(false)}
	_, err := b.ChangeDeletionSafety(ctx, change)
	require.NoError(t, err)
	now := current()
	assert.False(t, now.On)
	assert.Equal(t, "override", now.Source)
	assert.False(t, b.d.live.Current().SafeLinkedDeletion(), "in force for the next delete")

	_, err = b.ChangeDeletionSafety(ctx, change)
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err), "stale")
	_, err = b.ChangeDeletionSafety(ctx, &pb.ChangeDeletionSafetyRequest{Expected: current()})
	require.NoError(t, err)
	now = current()
	assert.True(t, now.On, "put back")
	assert.Equal(t, "default", now.Source)
	_, err = b.ChangeDeletionSafety(ctx, &pb.ChangeDeletionSafetyRequest{Expected: &pb.DeletionSetting{Key: "private"}})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWebWorkflowDefault(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := testPaths(t)
	b := openBrowser(t, p)
	before := b.dashboard(t).WorkflowDefault
	require.NotNil(t, before)
	assert.False(t, before.On)
	assert.Equal(t, "default", before.Source)

	// The default reaches web-filed tickets, and an explicit out wins over it.
	_, err := b.ChangeWorkflowDefault(ctx, &pb.ChangeWorkflowDefaultRequest{Expected: before, On: new(true)})
	require.NoError(t, err)
	now := b.dashboard(t).WorkflowDefault
	assert.True(t, now.On)
	assert.Equal(t, "override", now.Source)

	in, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "in", Title: "default in"})
	require.NoError(t, err)
	wf, err := b.d.agents.Flow().Of(ctx, ident.TicketID(in.Id))
	require.NoError(t, err)
	require.NotNil(t, wf)
	assert.Equal(t, tickets.WorkflowEpic, wf.Ctx.Kind)

	out, err := b.CreateTicket(ctx, &pb.CreateTicketRequest{RequestId: "out", Title: "explicit out", Workflow: new(false)})
	require.NoError(t, err)
	wf, err = b.d.agents.Flow().Of(ctx, ident.TicketID(out.Id))
	require.NoError(t, err)
	assert.Nil(t, wf)

	// Stale expected is refused, and putting back the file's value works.
	_, err = b.ChangeWorkflowDefault(ctx, &pb.ChangeWorkflowDefaultRequest{Expected: before, On: new(true)})
	assert.Equal(t, connect.CodeAborted, connect.CodeOf(err))
	_, err = b.ChangeWorkflowDefault(ctx, &pb.ChangeWorkflowDefaultRequest{Expected: now})
	require.NoError(t, err)
	back := b.dashboard(t).WorkflowDefault
	assert.False(t, back.On)
	assert.Equal(t, "default", back.Source)

	// Kept in state.db across a restart.
	_, err = b.ChangeWorkflowDefault(ctx, &pb.ChangeWorkflowDefaultRequest{Expected: back, On: new(true)})
	require.NoError(t, err)
	require.NoError(t, b.stop())
	b = openBrowser(t, p)
	assert.True(t, b.dashboard(t).WorkflowDefault.On)
	assert.Equal(t, "override", b.dashboard(t).WorkflowDefault.Source)
}

// The Settings page shows whose GitHub words are passed on, as a reload
// leaves it, and where each list comes from.
func TestWebShowsWhoseGitHubWordsArePassedOn(t *testing.T) {
	t.Parallel()
	b := openBrowser(t, testPaths(t))
	got := b.dashboard(t).GithubCommentAuthors
	require.Len(t, got, 1)
	assert.Equal(t, &pb.GitHubCommentAuthors{Key: config.KeyGitHubCommentAuthors, Source: "default"}, stripProto(got[0]))

	dir := b.d.live.Current().Repos[0].Path
	// browserWith wrote its web settings over the parsed config's, defaults
	// and all; a reload validates against them.
	b.d.opts.Config.Web.GitHubWebhookPath = config.DefaultGitHubWebhookPath
	b.d.opts.LoadConfig = func() (*config.Config, error) {
		return config.Parse(fmt.Appendf(nil, `default_harness: claude-code
harnesses:
  claude-code: {driver: stream-json, permissive: false}
  codex: {driver: app-server, permissive: false, model: example}
web: {enabled: true, listen: "127.0.0.1:0", github_comment_authors: [Bea, carl]}
repos: [{name: demo, path: %s, project: owner/demo, github_comment_authors: []}]
`, dir), b.d.opts.Paths.Config.Path, t.TempDir())
	}
	_, err := b.d.reload(t.Context(), ident.UserPrincipal())
	require.NoError(t, err)
	got = b.dashboard(t).GithubCommentAuthors
	require.Len(t, got, 2)
	assert.Equal(t, &pb.GitHubCommentAuthors{Key: config.KeyGitHubCommentAuthors, Set: true, Logins: []string{"Bea", "carl"}, Source: "file"}, stripProto(got[0]))
	assert.Equal(t, &pb.GitHubCommentAuthors{Key: "repos[demo].github_comment_authors", Repo: "demo", Set: true, Source: "file"}, stripProto(got[1]))
}

// stripProto is m as a fresh message, without the state a decoded one
// carries, so testify compares only its fields.
func stripProto(m *pb.GitHubCommentAuthors) *pb.GitHubCommentAuthors {
	return &pb.GitHubCommentAuthors{Key: m.Key, Repo: m.Repo, Set: m.Set, Logins: m.Logins, Source: m.Source}
}
