package agents

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// reviewPrompt returns the shared workflow's prompt state for a reviewer
// whose turn ended without a verdict: the message to send (empty when this
// agent is not a reviewer with an open review) and the number of prompts
// already recorded for it in the workflow row.
func (m *Manager) reviewPrompt(ctx context.Context, agent ident.AgentID, ticket ident.TicketID) (string, int, error) {
	if m.flow == nil || m.opts.Config == nil {
		return "", 0, nil
	}
	wf, err := m.reviewPromptRow(ctx, ticket)
	if err != nil {
		return "", 0, err
	}
	if wf == nil || wf.Ctx.Kind != tickets.WorkflowTask || !inReviewStage(wf.Stage) || wf.Ctx.Reviewer != agent {
		return "", 0, nil
	}
	count := 0
	if wf.Ctx.ReviewPromptAgent == agent {
		count = wf.Ctx.ReviewPrompts
	}
	var basis map[string]string
	if m.opts.State != nil && m.opts.State.ReviewBases != nil {
		heads, ok, err := m.opts.State.ReviewBases.Get(ctx, ticket, agent)
		if err != nil {
			return "", 0, err
		}
		if ok {
			basis = heads
		}
	}
	cli := m.opts.CLI
	if cli == "" {
		cli = "slop-bot"
	}
	return reviewPromptMessage(cli, ticket, wf, basis), count, nil
}

// reviewPromptRow reads the ticket's workflow row for prompting. An older
// ticket server cannot read rows, which counts as no row while the default is
// off.
func (m *Manager) reviewPromptRow(ctx context.Context, ticket ident.TicketID) (*tickets.Workflow, error) {
	wf, err := m.flow.Of(ctx, ticket)
	if errors.Is(err, ticketapi.ErrUnsupported) && !m.cfg().WorkflowDefaultsOn() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return wf, nil
}

// recordReviewPrompt records the prompt in the shared workflow row before it
// is queued. It returns false when the review has moved on (a verdict was
// recorded, the reviewer changed, or another host already prompted past this
// count), so the caller sends nothing.
func (m *Manager) recordReviewPrompt(ctx context.Context, agent ident.AgentID, ticket ident.TicketID, count int) (bool, error) {
	if m.flow == nil {
		return false, nil
	}
	_, err := m.flow.Change(ctx, ident.UserPrincipal(), ticket, &tickets.WorkflowChange{
		Event: tickets.WorkflowReviewPrompt{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorSystem}},
			Agent:             agent, Count: count,
		},
	})
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, tickets.ErrWorkflowRefused) {
		return false, err
	}
	wf, gErr := m.flow.Of(ctx, ticket)
	if gErr != nil {
		return false, gErr
	}
	if wf == nil || wf.Ctx.Kind != tickets.WorkflowTask || !inReviewStage(wf.Stage) || wf.Ctx.Reviewer != agent {
		return false, nil
	}
	// A retry after an ambiguous response may have landed on the first try.
	if wf.Ctx.ReviewPromptAgent == agent && wf.Ctx.ReviewPrompts == count {
		return true, nil
	}
	return false, nil
}

func reviewPromptMessage(cli string, ticket ident.TicketID, wf *tickets.Workflow, basis map[string]string) string {
	heads := basis
	if len(heads) == 0 {
		heads = reviewedHeads(wf)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are the reviewer for ticket %s, and your turn ended without recording a review verdict; the workflow is still in %s.\n", ticket, wf.Stage)
	if len(heads) == 0 {
		b.WriteString("You were given the submitted work to review (no PR head is recorded).\n")
	} else {
		b.WriteString("You were given these commits to review:\n")
		ids := make([]string, 0, len(heads))
		for id := range heads {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			fmt.Fprintf(&b, "- %s at %s\n", id, heads[id])
		}
	}
	fmt.Fprintf(&b, "Record exactly one verdict now with:\n  %s review approve --note 'LGTM: <what you checked>'\n  %s review request-changes --note 'Needs work: <what to fix>'\n", cli, cli)
	b.WriteString("A PR comment does not record a verdict and will not move the ticket.\n")
	return b.String()
}
