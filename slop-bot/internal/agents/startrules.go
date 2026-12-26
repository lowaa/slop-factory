package agents

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/startplan"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// startRules are the start rules over this host as it now is and rows, read
// once for all the tickets they are asked about.
func (m *Manager) startRules(ctx context.Context, rows *teamflow.Rows, cordoned bool) *startplan.Rules {
	return &startplan.Rules{
		Machine: m.opts.Machine, Config: m.cfg(), Cordoned: cordoned,
		Loaded: func(name string) bool {
			_, ok := m.opts.Harnesses.Harness(name)
			return ok
		},
		Workflow: &startWorkflow{m: m, ctx: ctx, rows: rows},
	}
}

// startWorkflow answers startplan's questions about the team workflow from
// one pass's rows, or from ticketing when there are none.
type startWorkflow struct {
	m    *Manager
	ctx  context.Context
	rows *teamflow.Rows
}

func (w *startWorkflow) Has(t *tickets.Ticket) bool {
	if w.m.opts.State == nil || w.m.flow == nil {
		return false
	}
	wf, err := w.m.flow.OfRows(w.ctx, w.rows, t.ID)
	return err == nil && wf != nil
}

func (w *startWorkflow) Pool(t *tickets.Ticket) (state.Pool, bool) {
	return w.m.workflowPool(w.ctx, w.rows, t)
}

func (w *startWorkflow) Blocked(t *tickets.Ticket) bool { return w.m.blockedStart(w.ctx, w.rows, t) }

func (w *startWorkflow) NeedsReviewer(t *tickets.Ticket, moved bool) bool {
	return w.m.reviewNeedsAgent(w.ctx, w.rows, t, moved)
}
