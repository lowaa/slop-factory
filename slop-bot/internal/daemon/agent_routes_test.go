package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// started is a daemon with one open ticket and a live agent on it, recorded
// but not running: enough for the routes that read and queue, and for the
// ones that answer a refusal.
type started struct {
	d      *Daemon
	user   *control.Client
	agent  *control.Client
	ticket string
}

func startAgentDaemon(t *testing.T) *started {
	t.Helper()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	user := userClient(p)
	id := usersTicket(t, user, &api.NewTicket{Title: "t"})
	return &started{d: d, user: user, agent: liveAgent(t, d, p, id), ticket: id}
}

// payloadOf decodes an event's payload as the type its event type documents.
func payloadOf[T any](t *testing.T, e *state.Event) T {
	t.Helper()
	var p T
	require.NoError(t, json.Unmarshal(e.Payload, &p), "%s payload %s", e.Type, e.Payload)
	return p
}

func errStatus(t *testing.T, err error) int {
	t.Helper()
	var apiErr *control.APIError
	require.ErrorAs(t, err, &apiErr)
	return apiErr.Status
}

func TestAutonomyIsReadAndSetOverTheSocket(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	got, err := control.Call(ctx, s.user, api.AutonomyRoute, nil)
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	set, err := control.Call(ctx, s.user, api.SetAutonomyRoute, &api.Autonomy{Enabled: true})
	require.NoError(t, err)
	assert.True(t, set.Enabled)
	got, err = control.Call(ctx, s.agent, api.AutonomyRoute, nil)
	require.NoError(t, err)
	assert.True(t, got.Enabled, "an agent reads it too")
	_, err = control.Call(ctx, s.user, api.SetAutonomyRoute, &api.Autonomy{Enabled: false})
	require.NoError(t, err)
	status, err := control.Call(ctx, s.user, api.StatusRoute, nil)
	require.NoError(t, err)
	assert.False(t, status.Autonomy)
}

func TestTellRoutes(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	_, err := control.Call(ctx, s.user, api.TellRoute, &api.Tell{To: "nobody", Text: "x"})
	assert.Equal(t, http.StatusNotFound, errStatus(t, err))

	told, err := control.Call(ctx, s.user, api.TellRoute, &api.Tell{To: "a1", Text: "do it"})
	require.NoError(t, err)
	assert.Equal(t, 1, told.Recipients)
	_, err = control.Call(ctx, s.user, api.TellRoute, &api.Tell{All: true, Merge: true, Text: "x"})
	assert.ErrorIs(t, err, control.ErrBadRequest, "a merge is for one agent's ticket")

	// --merge records the go-ahead and delivers it, ahead of the user's own
	// words.
	_, err = control.Call(ctx, s.user, api.TellRoute, &api.Tell{To: "a1", Merge: true, Text: "after the tests"})
	require.NoError(t, err)

	log, err := control.Call(ctx, s.user, api.InboxLogRoute, nil, control.Query(url.Values{"target": {"a1"}}))
	require.NoError(t, err)
	require.Len(t, *log, 2)
	assert.Equal(t, "do it", (*log)[0].Body)
	assert.Equal(t, "a1", (*log)[0].To)
	assert.Contains(t, (*log)[1].Body, "after the tests")
	assert.Contains(t, (*log)[1].Body, "authorised to merge", "the go-ahead leads")
	other, err := control.Call(ctx, s.user, api.InboxLogRoute, nil, control.Query(url.Values{"target": {"someone-else"}}))
	require.NoError(t, err)
	assert.Empty(t, *other, "the log of one target holds only its messages")
}

// What an agent says to the user (ask, discuss, ready-to-merge, done, a
// status note) is the manager's, and refused as not found while the agent
// isn't running, which a ticket's state alone can't make it; the user's
// lists of them are empty until one is.
func TestAgentVerbsAreRefusedWhileTheAgentIsNotRunning(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()
	calls := map[string]func() error{
		"ask": func() error {
			_, err := control.Call(ctx, s.agent, api.AskRoute, &api.NewAsk{Question: "q?"})
			return err
		},
		"discuss": func() error {
			_, err := control.Call(ctx, s.agent, api.DiscussRoute, &api.Discuss{Decision: "d"})
			return err
		},
		"ready to merge": func() error {
			_, err := control.Call(ctx, s.agent, api.ReadyToMergeRoute, &api.ReadyToMerge{PR: "https://example.test/pr/1"})
			return err
		},
		"done": func() error {
			_, err := control.Call(ctx, s.agent, api.DoneRoute, &api.Done{Summary: "s"})
			return err
		},
		"note": func() error {
			_, err := control.Call(ctx, s.agent, api.NoteRoute, &api.Note{Note: "n"})
			return err
		},
		"resolving what isn't a discussion": func() error {
			_, err := control.Call(ctx, s.user, api.ResolveRoute, &api.Resolve{Resolution: "r"}, control.Params(s.ticket))
			return err
		},
	}
	for name, call := range calls {
		err := call()
		require.Error(t, err, name)
		want := http.StatusNotFound
		if name == "resolving what isn't a discussion" {
			want = http.StatusConflict
		}
		assert.Equal(t, want, errStatus(t, err), name)
	}

	asks, err := control.Call(ctx, s.user, api.AsksRoute, nil)
	require.NoError(t, err)
	assert.Empty(t, *asks)
	discussions, err := control.Call(ctx, s.user, api.DiscussionsRoute, nil)
	require.NoError(t, err)
	assert.Empty(t, *discussions)
}

func TestTheWorktreeRoutes(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	list, err := control.Call(ctx, s.user, api.WorktreesRoute, nil)
	require.NoError(t, err)
	assert.Empty(t, *list)

	_, err = control.Call(ctx, s.user, api.CleanWorktreesRoute, &api.CleanWorktrees{}, control.Params(s.ticket))
	require.Error(t, err, "a live agent's worktrees are in use")
	assert.Equal(t, http.StatusConflict, errStatus(t, err))
}

// The merge guard over the socket: an agent's merge is refused, and the
// refusal is on the event log for the user to see; what isn't a merge goes
// through.
func TestThePreToolRouteRefusesAnAgentsMergeAndRecordsIt(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	ok, err := control.Call(ctx, s.agent, api.PreToolRoute, &api.PreTool{Tool: "Bash", Command: "go test ./...", Cwd: "/"})
	require.NoError(t, err)
	assert.True(t, ok.Allow)
	assert.Empty(t, ok.Merge)

	refused, err := control.Call(ctx, s.agent, api.PreToolRoute, &api.PreTool{Tool: "Bash", Command: "gh pr merge 12", Cwd: "/"})
	require.NoError(t, err)
	assert.False(t, refused.Allow)
	assert.Equal(t, "pr_merge", refused.Merge)
	assert.NotEmpty(t, refused.Reason)

	evs, err := s.d.state.Events.ReadAfter(ctx, 0, 0)
	require.NoError(t, err)
	var recorded []api.MergeRefusedPayload
	for _, e := range evs {
		if e.Type == state.EventType(api.EventMergeRefused) {
			p := payloadOf[api.MergeRefusedPayload](t, &e)
			assert.Equal(t, "a1", string(e.Agent))
			recorded = append(recorded, p)
		}
	}
	require.Len(t, recorded, 1, "one refusal, one event")
	assert.Equal(t, "pr_merge", recorded[0].Kind)
}

// Whatever the ticketing system (the local store here), the merge guard
// holds an agent to slop-bot's user: the merge of a ticket unassigned, or
// given to someone else, is refused at the moment of the merge, AutoMerge
// or not.
func TestThePreToolRouteRefusesTheMergeOfATicketNoLongerTheUsers(t *testing.T) {
	t.Parallel()
	p := testPaths(t)
	d := newDaemon(t, p)
	run(t, d, p)
	ctx := context.Background()
	user := userClient(p)
	auto := true
	tk, err := control.Call(ctx, user, api.CreateTicketRoute, &api.NewTicket{Title: "t", Status: "open", AutoMerge: &auto})
	require.NoError(t, err)
	agent := liveAgent(t, d, p, tk.ID)
	const own, unproven = "https://github.com/o/app/pull/12", "https://github.com/o/lib/pull/12"
	require.NoError(t, d.state.Reviews.Put(ctx, &state.Review{Ticket: ident.TicketID(tk.ID), Repo: "app", URL: own, Number: 12, State: "open", Verified: true}))
	require.NoError(t, d.state.Reviews.Put(ctx, &state.Review{Ticket: ident.TicketID(tk.ID), Repo: "lib", URL: unproven, Number: 12, State: "open"}))
	assign := func(who string) {
		t.Helper()
		_, err := control.Call(ctx, user, api.AssignRoute, &api.Assign{Assignee: who}, control.Params(tk.ID))
		require.NoError(t, err)
	}
	mergeOf := func(url string) *api.PreToolVerdict {
		t.Helper()
		v, err := control.Call(ctx, agent, api.PreToolRoute, &api.PreTool{Tool: "Bash", Command: "gh pr merge " + url, Cwd: "/"})
		require.NoError(t, err)
		return v
	}
	merge := func() *api.PreToolVerdict { return mergeOf(own) }

	assign("me")
	assert.True(t, merge().Allow, "the user's AutoMerge ticket merges")
	v := mergeOf(unproven)
	assert.False(t, v.Allow, "a link that may be another slop-bot's ticket's PR isn't merged")
	assert.Contains(t, v.Reason, "a pull request slop-bot doesn't link to ticket "+tk.ID)
	for _, who := range []string{"", "grace"} {
		assign(who)
		v := merge()
		assert.False(t, v.Allow, "assigned to %q", who)
		assert.Contains(t, v.Reason, "isn't assigned to "+string(d.user)+" any more")
	}
	assign("me")
	assert.True(t, merge().Allow, "the user's again")
}

func TestTheStatusRouteListsTheLiveAgentsWithTheirTickets(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	status, err := control.Call(context.Background(), s.user, api.StatusRoute, nil)
	require.NoError(t, err)
	require.Len(t, status.Agents, 1)
	assert.Equal(t, "a1", status.Agents[0].ID)
	assert.Equal(t, s.ticket, status.Agents[0].Ticket)
	assert.Equal(t, "t", status.Agents[0].Title)
	assert.NotEmpty(t, status.Pools)
}
