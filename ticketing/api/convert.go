package api

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// Each type below has an Encode to its message and a Decode back. A field
// added to one of the contract's types has to be added here: the tests fill
// every field and fail on one that doesn't come back.

func mapSlice[A, B any](in []A, f func(A) B) []B {
	if in == nil {
		return nil
	}
	out := make([]B, len(in))
	for i := range in {
		out[i] = f(in[i])
	}
	return out
}

func toStrings[S ~string](in []S) []string {
	return mapSlice(in, func(s S) string { return string(s) })
}

func fromStrings[S ~string](in []string) []S { return mapSlice(in, func(s string) S { return S(s) }) }

func convertPtr[A, B ~string](p *A) *B {
	if p == nil {
		return nil
	}
	v := B(*p)
	return &v
}

func encodeTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func decodeTime(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

// EncodePrincipal is who makes a call. One that is neither the user nor an
// agent is nil, which decodes as nobody.
func EncodePrincipal(p ident.Principal) *pb.Principal {
	switch p.Kind {
	case ident.User, ident.Agent:
		return &pb.Principal{Agent: string(p.Agent), Ticket: string(p.Ticket)}
	}
	return nil
}

// DecodePrincipal reads a principal; without one it is the zero Principal,
// which every rule refuses. Half an agent stays an invalid agent, never the
// user.
func DecodePrincipal(p *pb.Principal) ident.Principal {
	switch {
	case p == nil:
		return ident.Principal{}
	case p.Agent == "" && p.Ticket == "":
		return ident.UserPrincipal()
	}
	return ident.AgentPrincipal(ident.AgentID(p.Agent), ident.TicketID(p.Ticket))
}

func encodeSpec(s *tickets.AgentSpec) *pb.AgentSpec {
	if s == nil {
		return nil
	}
	return &pb.AgentSpec{Harness: s.Harness, Model: s.Model, Effort: s.Effort}
}

func decodeSpec(s *pb.AgentSpec) *tickets.AgentSpec {
	if s == nil {
		return nil
	}
	return &tickets.AgentSpec{Harness: s.Harness, Model: s.Model, Effort: s.Effort}
}

// encodeShare keeps a zero Share as a message: in a change it unlinks.
func encodeShare(s *tickets.Share) *pb.Share {
	if s == nil {
		return nil
	}
	return &pb.Share{Project: s.Project, Issue: int64(s.Issue), Machine: string(s.Machine)}
}

func decodeShare(s *pb.Share) *tickets.Share {
	if s == nil {
		return nil
	}
	return &tickets.Share{Project: s.Project, Issue: int(s.Issue), Machine: ident.MachineID(s.Machine)}
}

func encodeRef(r tickets.TicketRef) *pb.TicketRef {
	return &pb.TicketRef{Id: string(r.ID), Title: r.Title, Status: string(r.Status)}
}

func decodeRef(r *pb.TicketRef) tickets.TicketRef {
	return tickets.TicketRef{ID: ident.TicketID(r.GetId()), Title: r.GetTitle(), Status: tickets.Status(r.GetStatus())}
}

// EncodeComment and DecodeComment carry a tickets.Comment.
func EncodeComment(c *tickets.Comment) *pb.Comment {
	return &pb.Comment{Id: c.ID, Ticket: string(c.Ticket), Author: EncodePrincipal(c.Author), Body: c.Body, CreatedAt: encodeTime(c.CreatedAt)}
}

func DecodeComment(c *pb.Comment) *tickets.Comment {
	return &tickets.Comment{
		ID: c.GetId(), Ticket: ident.TicketID(c.GetTicket()), Author: DecodePrincipal(c.GetAuthor()),
		Body: c.GetBody(), CreatedAt: decodeTime(c.GetCreatedAt()),
	}
}

// EncodeTicket and DecodeTicket carry a tickets.Ticket.
func EncodeTicket(t *tickets.Ticket) *pb.Ticket {
	out := &pb.Ticket{
		Id: string(t.ID), Title: t.Title, Body: t.Body, Status: string(t.Status), Assignee: string(t.AssigneeID),
		BlockedBy: mapSlice(t.BlockedBy, encodeRef), Agent: encodeSpec(&t.Agent), AutoMerge: t.AutoMerge,
		Urgent: t.Urgent, UrgentReason: t.UrgentReason, Background: t.Background, Needs: t.Needs,
		CreatedBy: EncodePrincipal(t.CreatedBy), Parent: string(t.Parent), Repos: t.Repos,
		Comments: mapSlice(t.Comments, func(c tickets.Comment) *pb.Comment { return EncodeComment(&c) }),
		Version:  t.Version, ClaimedBy: string(t.ClaimedBy), ClaimedHost: t.ClaimedHost,
		CreatedAt: encodeTime(t.CreatedAt), UpdatedAt: encodeTime(t.UpdatedAt),
	}
	if t.Share.Shared() {
		out.Share = encodeShare(&t.Share)
	}
	return out
}

func DecodeTicket(t *pb.Ticket) *tickets.Ticket {
	out := &tickets.Ticket{
		ID: ident.TicketID(t.GetId()), Title: t.GetTitle(), Body: t.GetBody(), Status: tickets.Status(t.GetStatus()),
		AssigneeID: tickets.UserID(t.GetAssignee()), BlockedBy: mapSlice(t.GetBlockedBy(), decodeRef),
		AutoMerge: t.GetAutoMerge(), Urgent: t.GetUrgent(), UrgentReason: t.GetUrgentReason(), Background: t.GetBackground(),
		Needs: t.GetNeeds(), CreatedBy: DecodePrincipal(t.GetCreatedBy()), Parent: ident.TicketID(t.GetParent()), Repos: t.GetRepos(),
		Comments: mapSlice(t.GetComments(), func(c *pb.Comment) tickets.Comment { return *DecodeComment(c) }),
		Version:  t.GetVersion(), ClaimedBy: ident.MachineID(t.GetClaimedBy()), ClaimedHost: t.GetClaimedHost(),
		CreatedAt: decodeTime(t.GetCreatedAt()), UpdatedAt: decodeTime(t.GetUpdatedAt()),
	}
	if spec := decodeSpec(t.GetAgent()); spec != nil {
		out.Agent = *spec
	}
	if share := decodeShare(t.GetShare()); share != nil {
		out.Share = *share
	}
	return out
}

func EncodeTickets(ts []*tickets.Ticket) []*pb.Ticket { return mapSlice(ts, EncodeTicket) }

// DecodeTickets is never nil, as no system's listing is.
func DecodeTickets(ts []*pb.Ticket) []*tickets.Ticket {
	return append([]*tickets.Ticket{}, mapSlice(ts, DecodeTicket)...)
}

// EncodeEdges and DecodeEdges carry one direction of a tickets.BlockerSet.
func EncodeEdges(es []tickets.BlockerEdge) []*pb.BlockerEdge {
	return mapSlice(es, func(e tickets.BlockerEdge) *pb.BlockerEdge {
		return &pb.BlockerEdge{Ticket: encodeRef(e.Ticket), AddedBy: EncodePrincipal(e.AddedBy)}
	})
}

func DecodeEdges(es []*pb.BlockerEdge) []tickets.BlockerEdge {
	return append([]tickets.BlockerEdge{}, mapSlice(es, func(e *pb.BlockerEdge) tickets.BlockerEdge {
		return tickets.BlockerEdge{Ticket: decodeRef(e.GetTicket()), AddedBy: DecodePrincipal(e.GetAddedBy())}
	})...)
}

// EncodeQuery and DecodeQuery carry a tickets.Query.
func EncodeQuery(q *tickets.Query) *pb.ListTicketsRequest {
	if q == nil {
		return &pb.ListTicketsRequest{}
	}
	return &pb.ListTicketsRequest{
		Statuses: toStrings(q.Statuses), Assignee: convertPtr[tickets.UserID, string](q.Assignee),
		Urgent: q.Urgent, Background: q.Background, AgentCreated: q.AgentCreated,
		Ids: toStrings(q.IDs), WithComments: q.WithComments, Limit: clampInt32(q.Limit), After: string(q.After),
	}
}

func DecodeQuery(q *pb.ListTicketsRequest) *tickets.Query {
	return &tickets.Query{
		Statuses: fromStrings[tickets.Status](q.Statuses), Assignee: convertPtr[string, tickets.UserID](q.Assignee),
		Urgent: q.Urgent, Background: q.Background, AgentCreated: q.AgentCreated,
		IDs: fromStrings[ident.TicketID](q.Ids), WithComments: q.WithComments, Limit: int(q.Limit), After: tickets.PageToken(q.After),
	}
}

func clampInt32(n int) int32 {
	const most = 1<<31 - 1
	return int32(max(min(n, most), -1)) // #nosec G115 -- clamped
}

// EncodeNew and DecodeNew carry a tickets.NewTicket. The request's id and
// principal are the caller's to set.
func EncodeNew(nt *tickets.NewTicket) *pb.CreateTicketRequest {
	return &pb.CreateTicketRequest{
		Title: nt.Title, Body: nt.Body, Status: string(nt.Status), Assignee: string(nt.Assignee), Agent: encodeSpec(&nt.Agent),
		AutoMerge: nt.AutoMerge, Urgent: nt.Urgent, UrgentReason: nt.UrgentReason, Background: nt.Background,
		Needs: nt.Needs, Repos: nt.Repos, BlockedOn: toStrings(nt.BlockedOn),
	}
}

func DecodeNew(r *pb.CreateTicketRequest) *tickets.NewTicket {
	nt := &tickets.NewTicket{
		Title: r.Title, Body: r.Body, Status: tickets.Status(r.Status), Assignee: tickets.UserID(r.Assignee),
		AutoMerge: r.AutoMerge, Urgent: r.Urgent, UrgentReason: r.UrgentReason, Background: r.Background,
		Needs: r.Needs, Repos: r.Repos, BlockedOn: fromStrings[ident.TicketID](r.BlockedOn),
	}
	if spec := decodeSpec(r.Agent); spec != nil {
		nt.Agent = *spec
	}
	return nt
}

func encodeList(l *[]string) *pb.StringList {
	if l == nil {
		return nil
	}
	return &pb.StringList{Values: *l}
}

func decodeList(l *pb.StringList) *[]string {
	if l == nil {
		return nil
	}
	return &l.Values
}

// EncodeChange and DecodeChange carry a tickets.TicketChange. The request's
// id, principal and ticket are the caller's to set.
func EncodeChange(c *tickets.TicketChange) *pb.UpdateTicketRequest {
	out := &pb.UpdateTicketRequest{
		Title: c.Title, Body: c.Body, Status: convertPtr[tickets.Status, string](c.Status), Agent: encodeSpec(c.Agent),
		AutoMerge: c.AutoMerge, Background: c.Background, Needs: encodeList(c.Needs), Repos: encodeList(c.Repos),
		IfStatus: convertPtr[tickets.Status, string](c.IfStatus), IfAgent: encodeSpec(c.IfAgent), IfVersion: c.IfVersion, Comment: c.Comment,
		Share: encodeShare(c.Share), IfShare: encodeShare(c.IfShare),
	}
	if c.Urgent != nil {
		out.Urgent = &pb.UrgentChange{Urgent: c.Urgent.Urgent, Reason: c.Urgent.Reason}
	}
	return out
}

func DecodeChange(r *pb.UpdateTicketRequest) *tickets.TicketChange {
	out := &tickets.TicketChange{
		Title: r.Title, Body: r.Body, Status: convertPtr[string, tickets.Status](r.Status), Agent: decodeSpec(r.Agent),
		AutoMerge: r.AutoMerge, Background: r.Background, Needs: decodeList(r.Needs), Repos: decodeList(r.Repos),
		IfStatus: convertPtr[string, tickets.Status](r.IfStatus), IfAgent: decodeSpec(r.IfAgent), IfVersion: r.IfVersion, Comment: r.Comment,
		Share: decodeShare(r.Share), IfShare: decodeShare(r.IfShare),
	}
	if r.Urgent != nil {
		out.Urgent = &tickets.UrgentChange{Urgent: r.Urgent.Urgent, Reason: r.Urgent.Reason}
	}
	return out
}

// EncodeEvent and DecodeEvent carry a tickets.TicketEvent.
func EncodeEvent(e *tickets.TicketEvent) *pb.Event {
	return &pb.Event{Cursor: string(e.Cursor), Kind: string(e.Kind), Ticket: string(e.Ticket), By: EncodePrincipal(e.By), At: encodeTime(e.At)}
}

func DecodeEvent(e *pb.Event) *tickets.TicketEvent {
	return &tickets.TicketEvent{
		Cursor: tickets.Cursor(e.GetCursor()), Kind: tickets.EventKind(e.GetKind()), Ticket: ident.TicketID(e.GetTicket()),
		By: DecodePrincipal(e.GetBy()), At: decodeTime(e.GetAt()),
	}
}
