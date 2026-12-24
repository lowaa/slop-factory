package triggers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex/sqlitextest"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// A sweep that can't read what tells a ticket's changes from the others' is
// an error, and files nothing: counting every change of the ticket's own work
// would file an audit for work the audit isn't about.
func TestSweepFailsWhenTheStateThatAttributesChangesCantBeRead(t *testing.T) {
	t.Parallel()
	for table, why := range map[string]string{
		"reviews":             "the reviews that exclude a ticket's PRs",
		"ticket_branches":     "the branches recorded as tickets'",
		"ticket_branch_names": "the store ids that name tickets' branches",
	} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			o, h, _ := fixture(t)
			clk := clock.NewFake(o.Clock.Now())
			db := sqlitextest.Open(t, state.Migrations())
			o.State = state.New(db, clk)
			t.Cleanup(func() { _ = o.State.Close() })
			ctx := t.Context()
			s := New(o)
			sweep(t, s)
			_, err := o.Tickets.Create(ctx, ident.UserPrincipal(), &tickets.NewTicket{Title: "debt", Repos: []string{"app"}, Background: true})
			require.NoError(t, err)
			h.head = "changed"
			h.changes = []Change{{PR: 1, Lines: 100}}
			require.NoError(t, sqlitextest.Exec(t, db, "DROP TABLE "+table))

			err = s.Sweep(ctx)
			require.Error(t, err, why)
			assert.ErrorContains(t, err, "app/check")
			for _, p := range s.Progress() {
				assert.Empty(t, p.OpenTicket, "nothing is filed on a count that couldn't be made")
			}
		})
	}
}
