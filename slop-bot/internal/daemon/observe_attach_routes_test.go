package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
)

func TestTranscriptQueriesAreParsedOrRefused(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 9, 0, 0, 123, time.UTC)
	parse := func(rawQuery string) (*transcriptQuery, error) {
		return parseTranscriptQuery(&control.Request{Request: httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)})
	}

	got, err := parse(url.Values{"tail": {"5"}, "after": {"2"}, "before": {"9"}, "since": {at.Format(time.RFC3339Nano)}, "full": {""}, "follow": {""}}.Encode())
	require.NoError(t, err)
	assert.Equal(t, &transcriptQuery{tail: 5, after: 2, before: 9, since: at, full: true, follow: true}, got)
	got, err = parse("")
	require.NoError(t, err)
	assert.Equal(t, &transcriptQuery{}, got, "everything is optional")

	for _, bad := range []string{"tail=-1", "tail=x", "after=1.5", "after=-3", "before=-1", "since=yesterday"} {
		_, err = parse(bad)
		assert.ErrorIs(t, err, control.ErrBadRequest, bad)
	}
}

// A transcript or a watch of what isn't an agent, or of a bad query, is
// refused before any stream starts.
func TestTranscriptAndWatchRefuseWhatTheyCannotFollow(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	for name, open := range map[string]func(target string, q url.Values) error{
		"transcript": func(target string, q url.Values) error {
			_, err := control.OpenStream(ctx, s.user, api.TranscriptRoute, nil, control.Params(target), control.Query(q))
			return err
		},
		"watch": func(target string, q url.Values) error {
			_, err := control.OpenStream(ctx, s.user, api.WatchRoute, nil, control.Params(target), control.Query(q))
			return err
		},
	} {
		err := open("nobody", nil)
		require.Error(t, err, name)
		assert.Equal(t, http.StatusNotFound, errStatus(t, err), "%s of no agent", name)
	}
	_, err := control.OpenStream(ctx, s.user, api.TranscriptRoute, nil, control.Params("a1"), control.Query(url.Values{"tail": {"x"}}))
	assert.ErrorIs(t, err, control.ErrBadRequest)
}

// The agent's ticket names the agent too, once it has had one: `watch 1`.
func TestAWatchNamesAnAgentByItsTicket(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	stream, err := control.OpenStream(context.Background(), s.user, api.WatchRoute, nil, control.Params(s.ticket))
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()
	first, err := stream.Next()
	require.NoError(t, err)
	assert.Equal(t, api.EventWatchStarted, first.Type)
	assert.JSONEq(t, `{"state":"starting"}`, string(first.Payload), "who it watches, and how that agent is")
}

// The attach routes refuse an agent that isn't there, or that isn't
// attached, before they touch anything.
func TestTheAttachRoutesRefuseAnAgentThatIsNotThere(t *testing.T) {
	t.Parallel()
	s := startAgentDaemon(t)
	ctx := context.Background()

	_, err := control.OpenStream(ctx, s.user, api.AttachRoute, &api.AttachRequest{}, control.Params("a1"))
	assert.ErrorIs(t, err, control.ErrBadRequest, "attach needs a holder")
	_, err = control.OpenStream(ctx, s.user, api.AttachRoute, &api.AttachRequest{Holder: "h"}, control.Params("nobody"))
	assert.Equal(t, http.StatusNotFound, errStatus(t, err))
	_, err = control.OpenStream(ctx, s.user, api.AttachRoute, &api.AttachRequest{Holder: "h", Reattach: true}, control.Params("nobody"))
	require.Error(t, err)

	_, err = control.Call(ctx, s.user, api.LaunchedRoute, &api.Launched{Holder: "h", PID: 1}, control.Params("a1"))
	require.Error(t, err, "no attach is open to launch a TUI in")
	_, err = control.Call(ctx, s.user, api.HandBackRoute, &api.HandBack{Holder: "h"}, control.Params("a1"))
	require.Error(t, err, "nothing to hand back")
	_, err = control.Call(ctx, s.user, api.DetachRoute, nil, control.Params("nobody"))
	assert.Equal(t, http.StatusNotFound, errStatus(t, err))
	_, err = control.Call(ctx, s.user, api.DetachRoute, nil, control.Params("a1"))
	require.Error(t, err, "a1 isn't attached")
	assert.ErrorIs(t, err, agents.ErrNotAttached)
}

// Only one thing ends an attach session: whoever claims it first, and the
// first outcome stands.
func TestAnAttachSessionIsEndedOnce(t *testing.T) {
	t.Parallel()
	s := &attachSession{done: make(chan struct{})}
	assert.True(t, s.claim())
	assert.False(t, s.claim(), "a hand-back and a hang-up don't both end it")

	s.finish(agents.HandBackOutcome("resumed"), nil)
	s.finish(agents.HandBackOutcome("finished"), assert.AnError)
	<-s.done
	assert.Equal(t, agents.HandBackOutcome("resumed"), s.outcome)
	assert.NoError(t, s.err)

	got, err := outcome(s.outcome, s.err)
	require.NoError(t, err)
	assert.Equal(t, "resumed", got.Outcome)
	_, err = outcome("", assert.AnError)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestWorktreeAndLimitViewsCarryWhatTheyHold(t *testing.T) {
	t.Parallel()
	reasons := []worktree.Reason{{Kind: "unpushed", Detail: "2 commits"}}
	assert.Equal(t, []api.WorktreeReason{{Kind: "unpushed", Detail: "2 commits"}}, apiReasons(reasons))
	assert.Empty(t, apiReasons(nil))

	resets := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	reported := resets.Add(-time.Hour)
	assert.Equal(t, api.HarnessLimit{Harness: "codex", Window: "weekly", UsedPercent: 80, ResetsAt: resets, ReportedAt: reported,
		LapsesAt: resets, Threshold: 90, Held: true, Weekly: true, BackgroundHeld: true},
		apiLimit(&agents.HarnessLimit{Harness: "codex", Window: "weekly", UsedPercent: 80, ResetsAt: resets, ReportedAt: reported,
			LapsesAt: resets, Threshold: 90, Held: true, Weekly: true, BackgroundHeld: true}))

	landed := []worktree.Landing{{Commit: "abc", Detail: "branch slop/1: merged"}}
	apiLandings := []api.WorktreeLanding{{Commit: "abc", Detail: "branch slop/1: merged"}}
	wt := apiWorktree(&agents.WorktreeEntry{
		Agent:    &state.Agent{ID: "a1", Ticket: "1", State: state.StateWorking},
		Worktree: state.Worktree{Repo: "app", Path: "/w/1-app", Branch: "slop/1"},
		Status:   agents.WorktreeKept, Reasons: reasons, Landed: landed, Err: assert.AnError,
	})
	assert.Equal(t, api.Worktree{
		Ticket: "1", Agent: "a1", AgentState: "working", Repo: "app", Path: "/w/1-app", Branch: "slop/1",
		Status: string(agents.WorktreeKept), Reasons: []api.WorktreeReason{{Kind: "unpushed", Detail: "2 commits"}}, Landed: apiLandings, Error: assert.AnError.Error(),
	}, wt)

	cleaned := apiCleaned(&worktree.CleanupResult{Worktree: &worktree.Worktree{Repo: "app", Path: "/w/1-app"}, Removed: true, Landed: landed, Err: assert.AnError})
	assert.Equal(t, api.CleanedWorktree{Repo: "app", Path: "/w/1-app", Removed: true, Reasons: []api.WorktreeReason{}, Landed: apiLandings, Error: assert.AnError.Error()}, cleaned)
	assert.Equal(t, api.Ask{ID: 3, Agent: "a1", Question: "q", Options: []string{"x"}, Recommend: "x"},
		*apiAsk(&state.Ask{ID: 3, From: "a1", Body: "q", Options: []string{"x"}, Recommendation: "x"}))
}
