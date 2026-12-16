package reviews

import "github.com/lowaa/slop-factory/ticketing/ident"

// LookupWaiters is how many lookups of ticket hold or wait on its lock.
func (s *Service) LookupWaiters(ticket ident.TicketID) int { return s.lookups.Waiters(ticket) }
