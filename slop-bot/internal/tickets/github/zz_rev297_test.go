package github

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// The issue was reopened once before (GitHub keeps state_reason "reopened"
// while it is open). The user marks the ticket done; GitHub answers the
// closing PATCH with a 502; the next poll reads the issue, still open and
// untouched.
func TestZZAFailedCloseOfAnOnceReopenedIssueReopensTheTicket(t *testing.T) {
	for name, reason := range map[string]string{"once reopened": "reopened", "never reopened": ""} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, f, a := setupWorkflowIssue(t)
			a.Reason, a.Updated = reason, time.Unix(1, 0).UTC()
			f.reply("PATCH "+left+"/42", errors.New("gh: Bad Gateway (HTTP 502)"))
			f.reply("GET "+left+"/42", a)
			_, err := s.ChangeWorkflow(ctx, ident.UserPrincipal(), "alpha:42", &tickets.WorkflowChange{
				Event: tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}}})
			require.ErrorIs(t, err, tickets.ErrOutcomeUnknown)
			tk, err := s.Get(ctx, "alpha:42")
			require.NoError(t, err)
			wf, err := s.GetWorkflow(ctx, "alpha:42")
			require.NoError(t, err)
			assert.Equal(t, tickets.StageDone, wf.Stage)
			assert.Equal(t, tickets.StatusDone, tk.Status)
		})
	}
}
