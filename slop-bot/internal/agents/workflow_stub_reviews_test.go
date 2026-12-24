package agents_test

import (
	"context"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

type testReviews struct {
	rv      *state.Review
	err     error
	pulls   map[string]*forge.Review
	pullErr error
}

func (s testReviews) Check(context.Context, ident.TicketID, string) (*state.Review, error) {
	return s.rv, s.err
}
func (s testReviews) PullRequest(_ context.Context, _ ident.TicketID, url string) (*forge.Review, error) {
	if s.pullErr != nil {
		return nil, s.pullErr
	}
	return s.pulls[url], nil
}
func (s testReviews) Refresh(context.Context, ident.TicketID) []state.Review {
	if s.rv == nil {
		return nil
	}
	return []state.Review{*s.rv}
}
func (s testReviews) RefreshSoon(ident.TicketID) {}
