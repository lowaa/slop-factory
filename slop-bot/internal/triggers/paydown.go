package triggers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (s *Service) namespace() string {
	return "trigger/" + s.opts.Config.Current().Ticketing.System + "/"
}

// CheckPaydown reports whether the agent is filing an audit paydown and
// refuses a filing outside its allowance. Call it inside debt.Service.PayDown.
// Unlinked filings need no lock because an audit cannot make one.
func (s *Service) CheckPaydown(ctx context.Context, parent ident.TicketID, linked bool) (bool, error) {
	limit, err := s.auditLimit(ctx, parent)
	if err != nil || limit == nil {
		return false, err
	}
	if !linked {
		return false, fmt.Errorf("%w: an audit paydown requires --debt", tickets.ErrInvalid)
	}
	// Count even completed or cancelled tickets, across all the audit's agents.
	children, err := tickets.ListAll(ctx, s.opts.Tickets, &tickets.Query{AgentCreated: new(true)})
	if err != nil {
		return false, err
	}
	n := 0
	for _, t := range children {
		if t.Parent == parent {
			n++
		}
	}
	if n >= *limit {
		return false, fmt.Errorf("%w: audit %s has reached its limit of %d paydown tickets", tickets.ErrInvalid, parent, *limit)
	}
	return true, nil
}

func (s *Service) auditLimit(ctx context.Context, parent ident.TicketID) (*int, error) {
	positions, err := s.opts.State.Cursors.Positions(ctx, s.namespace())
	if err != nil {
		return nil, err
	}
	for _, raw := range positions {
		var pos position
		if err := json.Unmarshal([]byte(raw), &pos); err != nil {
			return nil, err
		}
		if pos.AuditLimit == nil {
			continue
		}
		if pos.Pending == "" {
			if pos.Ticket == parent {
				return pos.AuditLimit, nil
			}
			continue
		}
		// The agent may start before the final cursor write, or even when
		// Create's response was lost. Use the same marker as recoverFiling.
		tk, err := s.opts.Tickets.Get(ctx, parent)
		if err != nil {
			return nil, err
		}
		if tk.CreatedBy.IsUser() && strings.Contains(tk.Body, pos.marker()) {
			return pos.AuditLimit, nil
		}
	}
	return nil, nil
}
