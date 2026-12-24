package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// guardProver is the merge guard's mergeguard.Prover: reviews' evidence
// rule, asked on the spot. It reads the daemon's reviews when asked, as
// they are built after the guard.
type guardProver struct{ d *Daemon }

func (p guardProver) Prove(ctx context.Context, ticket ident.TicketID, t *mergeguard.Target) (*state.Review, error) {
	if p.d.reviews == nil {
		return nil, nil
	}
	rv, err := p.d.reviews.Prove(ctx, ticket, &reviews.PRRef{URL: t.URL, Host: t.Host, Project: t.Project, Number: t.Number, Branch: t.Branch})
	if errors.Is(err, reviews.ErrMismatch) {
		return nil, fmt.Errorf("%w: %w", mergeguard.ErrNotTicketsPR, err)
	}
	return rv, err
}
