package githubwatch_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubwatch"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

// hooked is a world whose webhook has worked: its repo is polled as a
// backstop.
func hooked(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.webhook = true
	w.start()
	w.poll()
	w.delivered(app, "issues", "ann")
	w.poll()
	w.poll()
	return w
}

// after is a Poll some time on: what it told, and whether it read the repo.
func (w *world) after(d time.Duration) (told []string, read bool) {
	w.t.Helper()
	w.clock.Advance(d)
	w.told, w.github.calls = nil, nil
	require.NoError(w.t, w.watcher.Poll(w.t.Context()))
	return w.told, len(w.github.calls) > 0
}

// says is a comment by ann on issue 7.
func (w *world) says(body string) {
	w.write("/issues/comments", "ann", body, row{"issue_url": "https://api.github.com/repos/octo/app/issues/7"})
}

func (w *world) delivered(project, kind, actor string) {
	w.watcher.Delivered(&githubwatch.Delivery{Project: project, Kind: kind, Actor: actor})
}

func (w *world) heard() *state.GitHubHeard {
	w.t.Helper()
	from, err := w.st.GitHubWatches.Since(w.t.Context(), state.GitHubWatch{Repo: "app", Project: app}, w.clock.Now())
	require.NoError(w.t, err)
	return &from.Heard
}

func (w *world) woken() bool {
	select {
	case <-w.watcher.Wake():
		return true
	default:
		return false
	}
}

func TestADeliveryIsReadAtOnceAndToldOnce(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.woken()
	w.clock.Advance(5 * time.Minute)
	w.issue(7, nil)
	w.says("hello")
	w.delivered("Octo/App", "issue_comment", "ann")
	assert.True(t, w.woken())
	at := w.clock.Now()
	told, _ := w.after(0)
	require.Len(t, told, 1)
	assert.Contains(t, told[0], "@ann commented")
	assert.True(t, w.heard().Delivered.Equal(at))

	w.delivered(app, "issue_comment", "ann")
	told, read := w.after(time.Minute)
	assert.True(t, read)
	assert.Empty(t, told, "delivered again")
	told, read = w.after(githubwatch.Backstop)
	assert.True(t, read)
	assert.Empty(t, told, "and polled")
	assert.True(t, w.heard().Missed.IsZero())
}

func TestDeliveriesOutOfOrderTellTheSame(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.clock.Advance(5 * time.Minute)
	w.issue(7, nil)
	w.says("first")
	w.clock.Advance(time.Second)
	w.says("second")
	// The second's delivery comes first; the first's after both were read.
	w.delivered(app, "issue_comment", "ann")
	told, _ := w.after(0)
	require.Len(t, told, 1)
	assert.Less(t, strings.Index(told[0], "first"), strings.Index(told[0], "second"))
	w.delivered(app, "issue_comment", "ann")
	told, _ = w.after(time.Minute)
	assert.Empty(t, told)
}

func TestDeliveriesThatAreNotForTheWatchDoNothing(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.woken()
	w.delivered("octo/lib", "issues", "ann")
	w.delivered("", "issues", "ann")
	w.delivered(app, "check_run", "ann")
	w.delivered(app, "push", "ann")
	assert.False(t, w.woken())
	_, read := w.after(5 * time.Minute)
	assert.False(t, read)
}

// Agents write as the user: their every comment mustn't cost a read.
func TestWhatTheUserAndBotsDidIsReadAtThePollsPace(t *testing.T) {
	t.Parallel()
	for _, by := range []githubwatch.Delivery{{Actor: "OWNER"}, {Actor: "dependabot[bot]"}, {Actor: "Copilot", Bot: true}} {
		w := hooked(t)
		w.woken()
		by.Project, by.Kind = app, "pull_request"
		w.watcher.Delivered(&by)
		assert.False(t, w.woken())
		_, read := w.after(w.watcher.Tick())
		assert.False(t, read)
		_, read = w.after(githubwatch.Every)
		assert.True(t, read)
		_, read = w.after(githubwatch.Every)
		assert.False(t, read)
	}
}

func TestWhatTheUserDidDoesNotHideWhatTheWebhookMissed(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.issue(7, nil)
	w.says("unheard")
	w.delivered(app, "pull_request", "owner")
	told, _ := w.after(githubwatch.Every)
	assert.Len(t, told, 1)
	assert.False(t, githubwatch.Working(w.heard()))
	_, read := w.after(githubwatch.Every)
	assert.True(t, read)
}

func TestABurstOfDeliveriesIsReadOnceAMinute(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.delivered(app, "issues", "ann")
	_, read := w.after(5 * time.Minute)
	assert.True(t, read)
	w.delivered(app, "issues", "ann")
	_, read = w.after(30 * time.Second)
	assert.False(t, read)
	_, read = w.after(w.watcher.Tick())
	assert.True(t, read)
}

// GitHub's lists can lag behind its deliveries.
func TestWhatADeliveryWasTooEarlyForIsReadSoonAfter(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.delivered(app, "issue_comment", "ann")
	told, _ := w.after(5 * time.Minute)
	assert.Empty(t, told)
	w.issue(7, nil)
	w.says("late")
	told, _ = w.after(githubwatch.Every)
	assert.Len(t, told, 1)
	assert.True(t, w.heard().Missed.IsZero(), "it was announced")
	_, read := w.after(githubwatch.Every)
	assert.False(t, read, "back to the backstop")
}

func TestAWebhookThatStoppedIsNoticedAndPolledFor(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.issue(7, nil)
	w.says("unheard")
	_, read := w.after(githubwatch.Every)
	assert.False(t, read)
	told, _ := w.after(githubwatch.Backstop)
	assert.Len(t, told, 1)
	assert.True(t, w.heard().Missed.Equal(w.clock.Now()))
	assert.False(t, githubwatch.Working(w.heard()))

	w.says("another")
	told, _ = w.after(githubwatch.Every)
	assert.Len(t, told, 1, "polled as without one")

	w.start()
	w.poll()
	_, read = w.after(githubwatch.Every)
	assert.True(t, read, "a restart knows it too")

	w.delivered(app, "issues", "ann")
	w.after(githubwatch.Every)
	w.after(githubwatch.Every)
	assert.True(t, githubwatch.Working(w.heard()))
	_, read = w.after(githubwatch.Every)
	assert.False(t, read)
}

func TestWhatCameWhileSlopBotWasAwayIsNotTheWebhooksFault(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.start()
	w.issue(7, nil)
	w.says("meanwhile")
	told, _ := w.after(time.Hour)
	assert.Len(t, told, 1)
	assert.True(t, w.heard().Missed.IsZero())
	_, read := w.after(githubwatch.Every)
	assert.False(t, read, "the backstop goes on")
}

func TestWithoutAWebhookEachPollReads(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.webhook = false
	w.start()
	assert.Equal(t, githubwatch.Every, w.watcher.Tick())
	w.poll()
	w.issue(7, nil)
	w.says("hello")
	told, read := w.after(githubwatch.Every)
	assert.True(t, read)
	assert.Len(t, told, 1)
	assert.True(t, w.heard().Missed.IsZero())
}

func TestADeliverysFailedReadIsTriedAgain(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{
		"away":    errors.New("HTTP 502"),
		"refused": fmt.Errorf("%w: HTTP 403", githubapi.ErrRefused),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := hooked(t)
			w.clock.Advance(5 * time.Minute)
			w.issue(7, nil)
			w.says("hello")
			w.delivered(app, "issue_comment", "ann")
			at := w.clock.Now()
			w.github.fail["repos/"] = failure
			_ = w.watcher.Poll(t.Context())
			w.clock.Advance(githubwatch.Every)
			_ = w.watcher.Poll(t.Context())
			delete(w.github.fail, "repos/")
			told, _ := w.after(2 * githubwatch.Every)
			assert.Len(t, told, 1)
			assert.True(t, w.heard().Missed.IsZero())
			assert.True(t, w.heard().Delivered.Equal(at), "the delivery is kept")
		})
	}
}

func TestARepoNoLongerWatchedIsNotHeard(t *testing.T) {
	t.Parallel()
	w := hooked(t)
	w.cfg = &config.Config{Repos: []config.Repo{{Name: "app", Project: app}}}
	w.after(githubwatch.Every)
	w.woken()
	w.delivered(app, "issues", "ann")
	assert.False(t, w.woken())
}
