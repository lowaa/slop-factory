package githubhook_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/testwait"
)

type batch struct {
	repo       string
	deliveries []string
}

// gate is a queue whose handler reports each batch, then waits to be let go
// on (or for the queue to stop).
type gate struct {
	*githubhook.Queue
	t       *testing.T
	batches chan batch
	carryOn chan struct{}
	logs    bytes.Buffer
}

func newGate(t *testing.T, maxWaiting int) *gate {
	t.Helper()
	g := &gate{t: t, batches: make(chan batch), carryOn: make(chan struct{})}
	g.Queue = githubhook.NewQueue(githubhook.QueueOptions{
		MaxWaiting: maxWaiting, Logger: slog.New(slog.NewTextHandler(&g.logs, nil)),
		Handle: func(ctx context.Context, repo string, events []githubhook.Event) {
			b := batch{repo: repo}
			for _, ev := range events {
				b.deliveries = append(b.deliveries, ev.Delivery)
			}
			select {
			case g.batches <- b:
			case <-ctx.Done():
				return
			}
			select {
			case <-g.carryOn:
			case <-ctx.Done():
			}
		},
	})
	return g
}

func (g *gate) start() {
	g.t.Helper()
	require.NoError(g.t, g.Start(g.t.Context()))
	g.t.Cleanup(func() { assert.NoError(g.t, g.Stop(context.Background())) })
}

func (g *gate) add(repo, delivery string) error {
	return g.Add(g.t.Context(), githubhook.Event{Repo: repo, Delivery: delivery})
}

func (g *gate) next() batch {
	g.t.Helper()
	b, _ := testwait.Recv(g.t, "a batch of deliveries", g.batches)
	return b
}

func TestQueueCoalescesARepoWhileItIsBusy(t *testing.T) {
	t.Parallel()
	g := newGate(t, 0)
	g.start()
	require.NoError(t, g.add("o/a", "1"))
	assert.Equal(t, batch{"o/a", []string{"1"}}, g.next())
	for _, d := range [][2]string{{"o/a", "2"}, {"o/b", "3"}, {"o/a", "4"}, {"o/a", "2"}, {"o/a", "1"}} {
		require.NoError(t, g.add(d[0], d[1]))
	}
	g.carryOn <- struct{}{}
	assert.Equal(t, batch{"o/a", []string{"2", "4"}}, g.next(), "together, each once")
	g.carryOn <- struct{}{}
	assert.Equal(t, batch{"o/b", []string{"3"}}, g.next())
	g.carryOn <- struct{}{}
}

// The answer to GitHub waits for nothing: here the queue isn't even started.
func TestADeliveryIsAnsweredBeforeItIsHandled(t *testing.T) {
	t.Parallel()
	g := newGate(t, 1)
	h := githubhook.NewHandler(githubhook.Options{Secret: testSecret, Dispatcher: g.Add})
	send := func(delivery string) int {
		return post(t, h, "issues", delivery, map[string]any{
			"action": "opened", "issue": map[string]any{"number": 1}, "repository": map[string]any{"full_name": "o/a"},
		}, "").Code
	}
	assert.Equal(t, http.StatusNoContent, send("1"))
	assert.Equal(t, http.StatusNoContent, send("1"), "a repeat is taken, and ignored")
	assert.Equal(t, http.StatusServiceUnavailable, send("2"), "full")
	g.start()
	assert.Equal(t, []string{"1"}, g.next().deliveries)
	assert.Equal(t, http.StatusNoContent, send("2"), "one refused can be sent again")
	g.carryOn <- struct{}{}
	assert.Equal(t, []string{"2"}, g.next().deliveries)
	g.carryOn <- struct{}{}
}

func TestQueueForgetsOldDeliveriesAndNeverMatchesOnesWithoutAnID(t *testing.T) {
	t.Parallel()
	g := newGate(t, 100_000)
	const kept = 4096
	for i := range kept + 1 {
		require.NoError(t, g.add("o/a", strconv.Itoa(i)))
	}
	for _, d := range []string{"0", "4096", "", ""} {
		require.NoError(t, g.add("o/a", d))
	}
	g.start()
	got := g.next().deliveries
	assert.Equal(t, []string{"4096", "0", "", ""}, got[kept:])
	g.carryOn <- struct{}{}
}

func TestStoppingCancelsTheBatchAndRefusesMore(t *testing.T) {
	t.Parallel()
	g := newGate(t, 0)
	g.start()
	require.NoError(t, g.Start(t.Context()), "a second start is nothing")
	require.NoError(t, g.add("o/a", "1"))
	g.next()
	require.NoError(t, g.add("o/a", "2"))
	// The batch is never let go on: only its context ends it.
	require.NoError(t, g.Stop(testwait.Context(t, "the queue to stop")))
	assert.ErrorIs(t, g.add("o/a", "3"), githubhook.ErrQueueStopped)
	assert.Contains(t, g.logs.String(), "dropped at shutdown")
}

func TestStopGivesUpWithItsContext(t *testing.T) {
	t.Parallel()
	busy, release := make(chan struct{}), make(chan struct{})
	q := githubhook.NewQueue(githubhook.QueueOptions{Handle: func(context.Context, string, []githubhook.Event) {
		close(busy)
		<-release
	}})
	require.NoError(t, q.Start(t.Context()))
	require.NoError(t, q.Add(t.Context(), githubhook.Event{Repo: "o/a"}))
	testwait.Recv(t, "the batch to begin", busy)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, q.Stop(ctx), context.Canceled)
	close(release)
	require.NoError(t, q.Stop(testwait.Context(t, "the queue to stop")))
}

func TestAQueueThatNeverStartedStops(t *testing.T) {
	t.Parallel()
	q := newGate(t, 0)
	require.NoError(t, q.Stop(t.Context()))
	require.NoError(t, q.Start(t.Context()))
	assert.ErrorIs(t, q.add("o/a", "1"), githubhook.ErrQueueStopped)
	assert.Panics(t, func() { githubhook.NewQueue(githubhook.QueueOptions{}) })
}
