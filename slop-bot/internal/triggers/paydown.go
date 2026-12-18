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
		if pos.Pending == "" && pos.Ticket != parent {
			continue
		}
		if pos.Pending == "" && pos.AuditLimit != nil {
			return pos.AuditLimit, nil
		}
		limit, err := s.matchFiling(ctx, &pos, parent)
		if err != nil || limit != nil {
			return limit, err
		}
	}
	return nil, nil
}

// An agent can start before the final cursor write or before the first
// post-upgrade sweep. Match a pending create by the same nonce as recovery.
func (s *Service) matchFiling(ctx context.Context, pos *position, parent ident.TicketID) (*int, error) {
	tk, err := s.opts.Tickets.Get(ctx, parent)
	if err != nil {
		return nil, err
	}
	if !tk.CreatedBy.IsUser() || (pos.Pending != "" && !strings.Contains(tk.Body, pos.marker())) {
		return nil, nil
	}
	return pos.limitFor(tk), nil
}

// Older cursors didn't distinguish audits from plain-text triggers.
// The original audit brief explicitly allowed observations only.
func (pos *position) limitFor(tk *tickets.Ticket) *int {
	const reportOnly = "Review this repository’s health. The full audit brief is pending. Report observations only and leave the code unchanged."
	if pos.AuditLimit == nil && strings.Contains(tk.Body, "\n\n"+reportOnly+"\n\n<!-- slop-bot trigger ") {
		return new(0)
	}
	return pos.AuditLimit
}
