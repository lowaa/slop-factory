package agents

import (
	"context"
	"fmt"
	"sync"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// One slow forge must neither stall the ticket scheduler nor accumulate
// overlapping polls. Both loops stop before the daemon closes state.db.
func (m *Manager) runSchedulers(tick clock.Ticker) {
	defer close(m.done)
	defer tick.Stop()
	var scheduler sync.WaitGroup
	scheduler.Go(m.schedule)
	defer scheduler.Wait()
	for {
		select {
		case <-m.stop:
			return
		case <-tick.C():
			m.checkWaitingReviews(m.base)
		}
	}
}

func (m *Manager) checkWaitingReviews(ctx context.Context) {
	watches, err := m.opts.State.Agents.WaitingReviews(ctx)
	if err != nil {
		m.opts.Logger.Warn("agents: listing reviews awaiting merge", "err", err)
		return
	}
	// Queue all the results for one agent before waking it. Its first
	// delivery can take it out of waiting_merge.
	wake := false
	for i := range watches {
		if ctx.Err() != nil {
			return
		}
		w := &watches[i]
		queued, err := m.checkReview(ctx, w)
		if err != nil {
			m.opts.Logger.Warn("agents: checking a review awaiting merge", "agent", w.Agent, "ticket", w.Ticket, "err", err)
		}
		wake = wake || queued
		if wake && (i+1 == len(watches) || watches[i+1].Agent != w.Agent) {
			m.wakeForReviews(w.Agent)
			wake = false
		}
	}
}

func (m *Manager) checkReview(ctx context.Context, w *state.ReviewWatch) (bool, error) {
	// Check validates the project and ticket branch, even for a link the
	// forge couldn't verify when the agent gave it. A branch lookup can
	// find a different PR if the branch has since been reused.
	review, err := m.opts.Reviews.Check(ctx, w.Ticket, w.URL)
	if err != nil || review == nil {
		return false, err
	}
	if review.State != string(forge.StateMerged) && review.State != string(forge.StateClosed) {
		return false, nil
	}
	body := fmt.Sprintf("Review %s is %s. Verify what landed and check any remaining reviews and post-merge work. "+
		"A closed review may be unmerged. This notice grants no merge permission. "+
		"Run slop-bot done only when the ticket's goal is met.", review.URL, review.State)
	return m.opts.State.Messages.NotifyReview(ctx, w, body)
}

func (m *Manager) wakeForReviews(id ident.AgentID) {
	if r, ok := m.runner(id); ok {
		r.post(r.tellNow())
	} else {
		m.wakeParked(id)
	}
}
