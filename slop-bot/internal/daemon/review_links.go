package daemon

import (
	"context"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// recheckReviewLinks judges the review links made before there was evidence
// to link on (reviews.Recheck), and tells a ticket of a link it lost: until
// stores had ids, another slop-bot's PR of the same ticket number could be
// linked to it. Run hourly, it settles what the forge couldn't be asked.
func (d *Daemon) recheckReviewLinks(ctx context.Context) error {
	live := func(id ident.TicketID) bool {
		t, err := d.tickets.Get(ctx, id)
		return err == nil && !t.Status.Terminal()
	}
	done, err := d.reviews.Recheck(ctx, d.state.Reviews, live)
	for _, r := range done {
		if r.Outcome == reviews.OutcomeVerified {
			continue
		}
		d.opts.Logger.Info("reviews: a review linked before store ids isn't shown to be its ticket's",
			"ticket", r.Review.Ticket, "url", r.Review.URL, "outcome", r.Outcome, "why", r.Why)
		if r.Outcome != reviews.OutcomeDropped {
			continue
		}
		msg := fmt.Sprintf("slop-bot no longer links this ticket to %s (#%d): %s. Two slop-bots' tickets of the same number "+
			"used to share branch names, so it may be another slop-bot's. Nothing was changed on the forge. "+
			"`slop-bot branches %s` shows what is linked now.", r.Review.URL, r.Review.Number, r.Why, r.Review.Ticket)
		if _, err := d.tickets.Comment(ctx, ident.UserPrincipal(), r.Review.Ticket, msg); err != nil {
			d.opts.Logger.Warn("reviews: telling a ticket of a dropped review link", "ticket", r.Review.Ticket, "err", err)
		}
	}
	return err
}
