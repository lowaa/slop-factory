package local

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/uptrace/bun"

	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/sqlitex"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type ticketRow struct {
	bun.BaseModel `bun:"table:tickets"`

	ID             int64   `bun:"id,pk,autoincrement"`
	Title          string  `bun:"title"`
	Body           string  `bun:"body"`
	Status         string  `bun:"status"`
	Assignee       string  `bun:"assignee"`
	Harness        string  `bun:"harness"`
	Model          string  `bun:"model"`
	Effort         string  `bun:"effort"`
	AutoMerge      bool    `bun:"auto_merge"`
	Urgent         bool    `bun:"urgent"`
	UrgentReason   string  `bun:"urgent_reason"`
	Background     bool    `bun:"background"`
	PutOff         bool    `bun:"put_off"`
	PutOffReason   string  `bun:"put_off_reason"`
	Needs          string  `bun:"needs"`
	CreatedByAgent *string `bun:"created_by_agent"`
	ParentID       *int64  `bun:"parent_id"`
	Repos          string  `bun:"repos"`
	ShareProject   string  `bun:"share_project"`
	ShareIssue     int     `bun:"share_issue"`
	ShareMachine   string  `bun:"share_machine"`
	Version        int64   `bun:"version"`
	ClaimedBy      string  `bun:"claimed_by"`
	ClaimedHost    string  `bun:"claimed_host"`
	CreatedAt      int64   `bun:"created_at"`
	UpdatedAt      int64   `bun:"updated_at"`
}

type commentRow struct {
	bun.BaseModel `bun:"table:comments"`

	ID           int64   `bun:"id,pk,autoincrement"`
	TicketID     int64   `bun:"ticket_id"`
	AuthorAgent  *string `bun:"author_agent"`
	AuthorTicket *int64  `bun:"author_ticket"`
	Body         string  `bun:"body"`
	CreatedAt    int64   `bun:"created_at"`
}

type blockerRow struct {
	bun.BaseModel `bun:"table:blockers"`

	TicketID      int64   `bun:"ticket_id,pk"`
	BlockerID     int64   `bun:"blocker_id,pk"`
	AddedByAgent  *string `bun:"added_by_agent"`
	AddedByTicket *int64  `bun:"added_by_ticket"`
	CreatedAt     int64   `bun:"created_at"`
}

type eventRow struct {
	bun.BaseModel `bun:"table:events"`

	Seq      int64   `bun:"seq,pk,autoincrement"`
	Kind     string  `bun:"kind"`
	TicketID int64   `bun:"ticket_id"`
	ByAgent  *string `bun:"by_agent"`
	ByTicket *int64  `bun:"by_ticket"`
	At       int64   `bun:"at"`
}

// refRow is the other end of a blocker edge, with who added the edge.
type refRow struct {
	Owner         int64   `bun:"owner"`
	ID            int64   `bun:"id"`
	Title         string  `bun:"title"`
	Status        string  `bun:"status"`
	AddedByAgent  *string `bun:"added_by_agent"`
	AddedByTicket *int64  `bun:"added_by_ticket"`
}

// Local IDs are decimal row keys. A projection exposes only its remote names.
func (s *System) ticketID(id int64) ident.TicketID {
	if s.remote != nil {
		return s.remote.external(id)
	}
	return ident.TicketID(strconv.FormatInt(id, 10))
}

func (s *System) parseID(id ident.TicketID) (int64, error) {
	if s.remote != nil {
		return s.remote.internal(id)
	}
	n, err := strconv.ParseInt(string(id), 10, 64)
	// Canonical spellings only: "01" and "+1" are other ids to anything that
	// compares TicketIDs as strings, so they must not reach ticket 1 here.
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != string(id) {
		return 0, fmt.Errorf("%w: ticket %q", tickets.ErrNotFound, id)
	}
	return n, nil
}

// principalCols is how a principal is stored: an agent id and the agent's
// ticket, both nil for the user. The principal must already be valid.
func (s *System) principalCols(by ident.Principal) (*string, *int64, error) {
	if by.IsUser() {
		return nil, nil, nil
	}
	tid, err := s.parseID(by.Ticket)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: agent %s's ticket %q", tickets.ErrInvalidPrincipal, by.Agent, by.Ticket)
	}
	agent := string(by.Agent)
	return &agent, &tid, nil
}

func (s *System) principalOf(agent *string, ticket *int64) ident.Principal {
	if agent == nil || ticket == nil {
		return ident.UserPrincipal()
	}
	return ident.AgentPrincipal(ident.AgentID(*agent), s.ticketID(*ticket))
}

func (r *ticketRow) toTicket(s *System) (*tickets.Ticket, error) {
	var repos []string
	if err := json.Unmarshal([]byte(r.Repos), &repos); err != nil {
		return nil, fmt.Errorf("local: ticket %d's repos: %w", r.ID, err)
	}
	var needs []string
	if err := json.Unmarshal([]byte(r.Needs), &needs); err != nil {
		return nil, fmt.Errorf("local: ticket %d's needs: %w", r.ID, err)
	}
	t := &tickets.Ticket{
		ID:           s.ticketID(r.ID),
		Title:        r.Title,
		Body:         r.Body,
		Status:       tickets.Status(r.Status),
		AssigneeID:   tickets.UserID(r.Assignee),
		Agent:        tickets.AgentSpec{Harness: r.Harness, Model: r.Model, Effort: r.Effort},
		AutoMerge:    r.AutoMerge,
		Urgent:       r.Urgent,
		UrgentReason: r.UrgentReason,
		Background:   r.Background,
		PutOff:       r.PutOff,
		PutOffReason: r.PutOffReason,
		Needs:        tickets.NormalLabels(needs),
		CreatedBy:    s.principalOf(r.CreatedByAgent, r.ParentID),
		Repos:        repos,
		Share:        tickets.Share{Project: r.ShareProject, Issue: r.ShareIssue, Machine: ident.MachineID(r.ShareMachine)},
		Version:      strconv.FormatInt(r.Version, 10),
		ClaimedBy:    ident.MachineID(r.ClaimedBy),
		ClaimedHost:  r.ClaimedHost,
		CreatedAt:    sqlitex.Nanos.Decode(r.CreatedAt),
		UpdatedAt:    sqlitex.Nanos.Decode(r.UpdatedAt),
	}
	if r.ParentID != nil {
		t.Parent = s.ticketID(*r.ParentID)
	}
	return t, nil
}

// fromTicket writes t's editable fields onto r.
func (r *ticketRow) fromTicket(t *tickets.Ticket) {
	r.Title, r.Body, r.Status = t.Title, t.Body, string(t.Status)
	r.Assignee = string(t.AssigneeID)
	r.Harness, r.Model, r.Effort = t.Agent.Harness, t.Agent.Model, t.Agent.Effort
	r.AutoMerge, r.Urgent, r.UrgentReason, r.Background = t.AutoMerge, t.Urgent, t.UrgentReason, t.Background
	r.PutOff, r.PutOffReason = t.PutOff, t.PutOffReason
	r.Repos, r.Needs = encodeList(t.Repos), encodeList(t.Needs)
	r.ShareProject, r.ShareIssue, r.ShareMachine = t.Share.Project, t.Share.Issue, string(t.Share.Machine)
}

// encodeList is a list as its column holds it: a JSON array, never null.
func encodeList(l []string) string {
	if l == nil {
		l = []string{}
	}
	// Strings always encode.
	raw, _ := json.Marshal(l)
	return string(raw)
}

func (r *commentRow) toComment(s *System) *tickets.Comment {
	return &tickets.Comment{
		ID:        strconv.FormatInt(r.ID, 10),
		Ticket:    s.ticketID(r.TicketID),
		Author:    s.principalOf(r.AuthorAgent, r.AuthorTicket),
		Body:      r.Body,
		CreatedAt: sqlitex.Nanos.Decode(r.CreatedAt),
	}
}

func (r *refRow) toRef(s *System) tickets.TicketRef {
	return tickets.TicketRef{ID: s.ticketID(r.ID), Title: r.Title, Status: tickets.Status(r.Status)}
}

func (r *refRow) toEdge(s *System) tickets.BlockerEdge {
	return tickets.BlockerEdge{Ticket: r.toRef(s), AddedBy: s.principalOf(r.AddedByAgent, r.AddedByTicket)}
}

func (r *eventRow) toEvent(s *System) tickets.TicketEvent {
	return tickets.TicketEvent{
		Cursor: encodeCursor(r.Seq),
		Kind:   tickets.EventKind(r.Kind),
		Ticket: s.ticketID(r.TicketID),
		By:     s.principalOf(r.ByAgent, r.ByTicket),
		At:     sqlitex.Nanos.Decode(r.At),
	}
}

// Cursors are the event seq, zero-padded: tickets.Cursor is opaque, but
// this is the spelling every stored cursor already has.
func encodeCursor(seq int64) tickets.Cursor { return tickets.Cursor(fmt.Sprintf("%020d", seq)) }

// Page tokens are the id of the last ticket on the page: List pages by id,
// which is creation order.
func encodePage(id int64) tickets.PageToken { return tickets.PageToken(strconv.FormatInt(id, 10)) }

func decodePage(p tickets.PageToken) (int64, error) {
	if p == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(string(p), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%w: page token %q", tickets.ErrInvalid, p)
	}
	return n, nil
}

func decodeCursor(c tickets.Cursor) (int64, error) {
	if c == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(string(c), 10, 64)
	if err != nil || n < 0 || len(c) != 20 {
		return 0, fmt.Errorf("%w: %q", tickets.ErrInvalidCursor, c)
	}
	return n, nil
}
