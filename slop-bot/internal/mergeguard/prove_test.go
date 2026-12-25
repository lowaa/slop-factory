package mergeguard_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const secondPR = "https://github.com/o/app/pull/5"

// fakeProver answers what the test gives it and records what it was asked.
type fakeProver struct {
	rv        *state.Review
	err       error
	block     bool
	asked     []mergeguard.Target
	deadlines []time.Time
}

func (p *fakeProver) Prove(ctx context.Context, _ ident.TicketID, t *mergeguard.Target) (*state.Review, error) {
	p.asked = append(p.asked, *t)
	d, _ := ctx.Deadline()
	p.deadlines = append(p.deadlines, d)
	if p.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return p.rv, p.err
}

func guardProving(t *tickets.Ticket, g *fakeGrants, p mergeguard.Prover) *mergeguard.Guard {
	return mergeguard.New(&mergeguard.Options{
		Classifier: mergeguard.NewClassifier(inClone()), Tickets: &fakeTickets{t: t}, Grants: g, Links: ticketLinks(),
		Prover: p, ProveTimeout: time.Millisecond, Logger: slog.New(slog.DiscardHandler),
	})
}

// A ticket's second pull request, opened a moment ago, isn't linked yet:
// the guard asks for it to be proven on the spot, and merges it when it is
// the ticket's. Another ticket's still isn't merged, and one the forge
// can't answer for is held, with advice the agent can follow.
func TestTheGuardProvesAPullRequestNotLinkedYet(t *testing.T) {
	t.Parallel()
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	open := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress}
	proven := &state.Review{Ticket: "7", Repo: "app", URL: secondPR, Number: 5, Verified: true}
	notOurs := fmt.Errorf("%w: it merges slop-bot/t3/work, another ticket's branch", mergeguard.ErrNotTicketsPR)
	beforeLink := &fakeGrants{grant: &state.MergeGrant{Named: true}}
	for _, tc := range []struct {
		name    string
		ticket  *tickets.Ticket
		grants  *fakeGrants
		prover  *fakeProver
		command string
		reason  string
		advice  string
	}{
		{name: "AutoMerge, a second PR proven now", ticket: auto, prover: &fakeProver{rv: proven}, command: "gh pr merge 5"},
		{name: "AutoMerge, by URL", ticket: auto, prover: &fakeProver{rv: proven}, command: "gh pr merge " + secondPR},
		{name: "a go-ahead given before any link", ticket: open, grants: beforeLink, prover: &fakeProver{rv: proven}, command: "gh pr merge 5"},
		{name: "another ticket's PR", ticket: auto, prover: &fakeProver{err: notOurs}, command: "gh pr merge 5",
			reason: "the forge shows it isn't this ticket's", advice: "isn't yours to merge"},
		{name: "the forge can't be asked, AutoMerge", ticket: auto, prover: &fakeProver{err: errors.New("gh: rate limited")}, command: "gh pr merge 5",
			reason: "the forge couldn't be asked whether it is this ticket's (gh: rate limited)", advice: "try the merge again in a moment"},
		{name: "the forge can't be asked, a go-ahead", ticket: open, grants: beforeLink, prover: &fakeProver{err: errors.New("gh: rate limited")},
			command: "gh pr merge 5", reason: "couldn't be asked", advice: "slop-bot ready-to-merge --pr <url>"},
		{name: "it can't be told", ticket: auto, prover: &fakeProver{}, command: "gh pr merge 5",
			reason: "can't be told now", advice: "try the merge again in a moment"},
		{name: "the forge's answer isn't verified", ticket: auto, prover: &fakeProver{rv: &state.Review{Ticket: "7", Repo: "app", URL: secondPR, Number: 5}},
			command: "gh pr merge 5", reason: "can't be told now", advice: "try the merge again in a moment"},
		{name: "the forge is slow", ticket: auto, prover: &fakeProver{block: true}, command: "gh pr merge 5",
			reason: "couldn't be asked", advice: "try the merge again"},
		{name: "a go-ahead for the first PR", ticket: open, grants: named, prover: &fakeProver{rv: proven}, command: "gh pr merge 5",
			reason: "the user's go-ahead for ticket 7 isn't for " + secondPR},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grants := tc.grants
			if grants == nil {
				grants = &fakeGrants{}
			}
			v := guardProving(tc.ticket, grants, tc.prover).Check(context.Background(), agent, shell(tc.command))
			require.Len(t, tc.prover.asked, 1, "a PR no link is of is asked about")
			if tc.reason == "" {
				assert.True(t, v.Allow, v.Reason)
				return
			}
			assert.False(t, v.Allow)
			assert.Contains(t, v.Reason, tc.reason)
			assert.Contains(t, v.Reason, tc.advice)
		})
	}
}

// A linked PR is merged on its link, without asking the forge.
func TestTheGuardAsksNothingOfALinkedPullRequest(t *testing.T) {
	t.Parallel()
	p := &fakeProver{err: errors.New("not to be asked")}
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	v := guardProving(auto, &fakeGrants{}, p).Check(context.Background(), agent, shell("gh pr merge 3"))
	assert.True(t, v.Allow, v.Reason)
	assert.Empty(t, p.asked)
}

// One command's proving is bounded as a whole, not per pull request, so a
// slow forge can't hold the hook past its own wait.
func TestTheGuardBoundsACommandsProvingTogether(t *testing.T) {
	t.Parallel()
	auto := &tickets.Ticket{ID: "7", Status: tickets.StatusInProgress, AutoMerge: true}
	p := &fakeProver{rv: &state.Review{Ticket: "7", Repo: "app", URL: secondPR, Number: 5, Verified: true}}
	g := mergeguard.New(&mergeguard.Options{
		Classifier: mergeguard.NewClassifier(inClone()), Tickets: &fakeTickets{t: auto}, Grants: &fakeGrants{}, Links: ticketLinks(),
		Prover: p, Logger: slog.New(slog.DiscardHandler),
	})
	v := g.Check(context.Background(), agent, shell("gh pr merge 5 && gh pr merge 6"))
	require.True(t, v.Allow, v.Reason)
	require.Len(t, p.deadlines, 2)
	assert.False(t, p.deadlines[0].IsZero())
	assert.Equal(t, p.deadlines[0], p.deadlines[1], "both pull requests share one deadline")
}
