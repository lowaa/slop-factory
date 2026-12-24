package sharing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// AssigneesEvery is how often a shared ticket's issue is read for who is
// assigned to it on GitHub: each read is a call, where the rest of a pass
// calls only for what changed.
const AssigneesEvery = 5 * time.Minute

// watchAssignees tells the user when someone other than gh's account is
// assigned to r's issue on GitHub: they may have taken the work, and the
// user may want to unassign the ticket here, which stops its agent. Only
// the user does that; slop-bot only tells them, once for each new login.
func (s *Service) watchAssignees(ctx context.Context, r *state.IssueShare, t *tickets.Ticket) error {
	now := s.o.Clock.Now()
	if t.Status.Terminal() || r.Issue == 0 || now.Before(s.looked[r.Ticket].Add(AssigneesEvery)) {
		return nil
	}
	me, err := s.me(ctx)
	if err != nil {
		return err
	}
	// Counted before the read, so a failed one waits its turn too: the cap is
	// on calls made, not on reads that worked.
	s.looked[r.Ticket] = now
	i, err := s.readIssue(ctx, r.Project, r.Issue)
	if err != nil {
		return err
	}
	others := otherLogins(i.Assignees, me)
	seen := strings.Join(others, ",")
	if seen == r.ToldAssignees {
		return nil
	}
	told := strings.Split(r.ToldAssignees, ",")
	if fresh := slices.DeleteFunc(slices.Clone(others), func(l string) bool { return slices.Contains(told, l) }); len(fresh) > 0 {
		s.o.Teller.TellUser(ctx, fmt.Sprintf("ticket %s's shared issue (%s) is assigned to %s on GitHub. If they have taken the work, "+
			"unassign the ticket here (`slop-bot ticket assign %s \"\"`): its agent stops until it is assigned to you again. slop-bot leaves that to you.",
			r.Ticket, IssueURL(r.Project, r.Issue), strings.Join(fresh, ", "), r.Ticket))
	}
	// Kept as seen, so one unassigned and assigned again is news again.
	r.ToldAssignees = seen
	return s.o.Store.Put(context.WithoutCancel(ctx), r)
}

// otherLogins are the assignees but me, sorted.
func otherLogins(assignees []login, me string) []string {
	var out []string
	for _, a := range assignees {
		if a.Login != "" && !strings.EqualFold(a.Login, me) {
			out = append(out, a.Login)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
