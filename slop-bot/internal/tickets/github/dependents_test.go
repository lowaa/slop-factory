package github

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	closeIt = `PATCH repos/one/app/issues/42 {"state":"closed","state_reason":"not_planned"}`
	addIt   = `POST repos/two/app/issues/42/dependencies/blocked_by {"issue_id":333}`
	liftIt  = `DELETE repos/two/app/issues/42/dependencies/blocked_by/111 `
)

// cancelling is alpha:42 (issue 111), which beta:42 (222) waits on, and
// alpha:43 (333) to wait on instead, cancelled with the team workflow off
// and on.
type cancelling struct {
	*testing.T
	s          *System
	f          *script
	workflow   bool
	target     issue
	waits, new issue
}

func eachCancelling(t *testing.T, run func(c *cancelling)) {
	t.Helper()
	for name, workflow := range map[string]bool{"workflow off": false, "workflow on": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opts, f := fixture(t)
			c := &cancelling{T: t, s: start(t, opts, f), f: f, workflow: workflow,
				target: example("one/app", 111), waits: example("two/app", 222), new: example("one/app", 333)}
			c.new.Number = 43
			f.reply("GET "+left+list, []issue{c.target, c.new})
			f.reply("GET "+right+list, []issue{c.waits})
			c.s.poll(t.Context())
			if workflow {
				_, err := c.s.EnsureWorkflow(t.Context(), ident.UserPrincipal(), &tickets.Workflow{
					Ticket: "alpha:42", Stage: tickets.StageDevReady, Ctx: tickets.WorkflowCtx{Kind: tickets.WorkflowTask}})
				require.NoError(t, err)
			}
			run(c)
		})
	}
}

// cancel has GitHub say what waits on the ticket, as it does before anything
// is judged: the edge was made there, and no poll has seen it.
func (c *cancelling) cancel(d *tickets.DependentsDecision) error {
	user := ident.UserPrincipal()
	if c.workflow {
		c.f.reply("GET "+left+"/42"+blocking, []issue{c.waits})
		_, err := c.s.ChangeWorkflow(c.Context(), user, "alpha:42", &tickets.WorkflowChange{Event: tickets.WorkflowCancel{
			WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}, Dependents: d}})
		return err
	}
	at := c.target
	at.Dependencies = &dependencySummary{TotalBlocking: 1}
	c.f.reply("GET "+left+"/42", at)
	c.f.reply("GET "+left+"/42"+blocking, []issue{c.waits})
	status := tickets.StatusCancelled
	_, err := c.s.Update(c.Context(), user, "alpha:42", &tickets.TicketChange{Status: &status, Dependents: d})
	return err
}

func (c *cancelling) closes() {
	closed := c.target
	closed.State, closed.Reason = "closed", "not_planned"
	c.f.reply("PATCH "+left+"/42", closed)
}

func (c *cancelling) blockers() []ident.TicketID {
	t, err := c.s.Projection.Get(c.Context(), "beta:42")
	require.NoError(c, err)
	out := []ident.TicketID{}
	for _, b := range t.BlockedBy {
		out = append(out, b.ID)
	}
	return out
}

func (c *cancelling) status() tickets.Status {
	t, err := c.s.Projection.Get(c.Context(), "alpha:42")
	require.NoError(c, err)
	return t.Status
}

func TestCancellingAnIssueOthersWaitOnNeedsADecision(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		refused := (*tickets.DependentsError)(nil)
		require.ErrorAs(c, c.cancel(nil), &refused)
		assert.Equal(c, ident.TicketID("beta:42"), refused.Dependents[0].Ticket.ID)
		assert.Empty(c, c.f.writes, "nothing asked of GitHub")
		assert.NotEqual(c, tickets.StatusCancelled, c.status())
		assert.Equal(c, []ident.TicketID{"alpha:42"}, c.blockers())
	})
}

func TestCancellingAnIssueKeepsWhatWaitsBlocked(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.closes()
		require.NoError(c, c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked}))
		assert.Equal(c, []string{closeIt}, c.f.writes)
		assert.Equal(c, tickets.StatusCancelled, c.status())
		assert.Equal(c, []ident.TicketID{"alpha:42"}, c.blockers())
	})
}

// GitHub has the issue closed before an edge moves, and the new edge before
// the old one goes.
func TestCancellingAnIssueMovesItsEdgesOnGitHub(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.f.reply("GET "+left+"/43", c.new)
		c.closes()
		c.f.reply("GET "+right+"/42"+deps, []issue{c.target})
		c.f.reply("POST "+right+"/42/dependencies/blocked_by", nil)
		c.f.reply("GET "+right+"/42"+deps, []issue{c.target, c.new})
		c.f.reply("DELETE "+right+"/42/dependencies/blocked_by/111", nil)
		if c.workflow {
			c.closes()
		}
		require.NoError(c, c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: "alpha:43"}))
		assert.Equal(c, []string{closeIt, addIt, liftIt}, c.f.writes[:3])
		assert.Equal(c, tickets.StatusCancelled, c.status())
		assert.Equal(c, []ident.TicketID{"alpha:43"}, c.blockers())
	})
}

// The ticket to wait on instead has come to wait on the dependent, on GitHub
// since the last poll: refused before the issue is closed.
func TestAReplacementCycleMadeOnGitHubIsRefused(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.new.Dependencies = &dependencySummary{TotalBlockedBy: 1}
		c.f.reply("GET "+left+"/43", c.new)
		c.f.reply("GET "+left+"/43"+deps, []issue{c.waits})
		err := c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: "alpha:43"})
		require.ErrorIs(c, err, tickets.ErrCycle)
		assert.Empty(c, c.f.writes)
		assert.NotEqual(c, tickets.StatusCancelled, c.status())
	})
}

func TestAReplacementGitHubCannotShowIsRefused(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.f.reply("GET "+left+"/43", errors.New("boom"))
		err := c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsReplace, ReplaceWith: "alpha:43"})
		require.ErrorContains(c, err, "boom")
		assert.Empty(c, c.f.writes)
	})
}

// Cut short once the issue is closed, the ticket is one closed on GitHub: what
// waits on it is still held, and the same decision finishes the job.
func TestACutShortCancellationHoldsWhatWaits(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.closes()
		c.f.reply("GET "+right+"/42"+deps, []issue{c.target})
		c.f.reply("DELETE "+right+"/42/dependencies/blocked_by/111", errors.New("boom"))
		err := c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsUnblock})
		require.ErrorContains(c, err, "boom")
		if c.workflow {
			require.ErrorIs(c, err, tickets.ErrOutcomeUnknown, "the journal sends it again")
		} else {
			require.ErrorIs(c, err, ErrPartialWrite)
		}
		assert.Equal(c, []ident.TicketID{"alpha:42"}, c.blockers())

		c.closes()
		c.f.reply("GET "+right+"/42"+deps, []issue{c.target})
		c.f.reply("DELETE "+right+"/42/dependencies/blocked_by/111", nil)
		if c.workflow {
			c.closes()
		}
		require.NoError(c, c.cancel(&tickets.DependentsDecision{Choice: tickets.DependentsUnblock}))
		assert.Empty(c, c.blockers())
	})
}

// An issue closed on GitHub is cancelled already: what waits on it stays.
func TestAnIssueClosedOnGitHubKeepsWhatWaitsBlocked(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		require.ErrorIs(c, c.cancel(nil), tickets.ErrNeedsDependentsDecision, "which reads the edge in")
		closed := c.target
		closed.State, closed.Reason = "closed", "not_planned"
		c.f.reply("GET "+left+"/42", closed)
		got, err := c.s.Get(c.Context(), "alpha:42")
		require.NoError(c, err)
		assert.Equal(c, tickets.StatusCancelled, got.Status)
		assert.Equal(c, []ident.TicketID{"alpha:42"}, c.blockers())
		assert.Empty(c, c.f.writes, "nor is it opened again")
	})
}

// An issue of a project that isn't configured is no ticket here.
func TestAnIssueElsewhereNeedsNoDecision(t *testing.T) {
	t.Parallel()
	eachCancelling(t, func(c *cancelling) {
		c.waits = example("elsewhere/app", 444)
		c.closes()
		require.NoError(c, c.cancel(nil))
		assert.Equal(c, tickets.StatusCancelled, c.status())
	})
}
