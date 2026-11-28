package memory

import (
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// HoldComment is Comment stopped short of its commit, for tests of a write
// held open while others commit.
func HoldComment(s *System, by ident.Principal, id ident.TicketID, body string) (commit func() *tickets.Comment, err error) {
	staged, err := s.stageComment(by, id, body)
	if err != nil {
		return nil, err
	}
	return staged.commit, nil
}
