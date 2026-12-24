package api

import (
	"maps"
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
	return new(specOf(s))
}

// specOf is the zero spec for none.
func specOf(s *pb.AgentSpec) tickets.AgentSpec {
	return tickets.AgentSpec{Harness: s.GetHarness(), Model: s.GetModel(), Effort: s.GetEffort()}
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
		PutOff: t.PutOff, PutOffReason: t.PutOffReason,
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
		Agent: specOf(t.GetAgent()), AutoMerge: t.GetAutoMerge(), Urgent: t.GetUrgent(), UrgentReason: t.GetUrgentReason(), Background: t.GetBackground(),
		PutOff: t.GetPutOff(), PutOffReason: t.GetPutOffReason(),
		Needs: t.GetNeeds(), CreatedBy: DecodePrincipal(t.GetCreatedBy()), Parent: ident.TicketID(t.GetParent()), Repos: t.GetRepos(),
		Comments: mapSlice(t.GetComments(), func(c *pb.Comment) tickets.Comment { return *DecodeComment(c) }),
		Version:  t.GetVersion(), ClaimedBy: ident.MachineID(t.GetClaimedBy()), ClaimedHost: t.GetClaimedHost(),
		CreatedAt: decodeTime(t.GetCreatedAt()), UpdatedAt: decodeTime(t.GetUpdatedAt()),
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
		Needs: nt.Needs, Repos: nt.Repos, BlockedOn: toStrings(nt.BlockedOn), Workflow: EncodeWorkflow(nt.Workflow),
	}
}

func DecodeNew(r *pb.CreateTicketRequest) *tickets.NewTicket {
	return &tickets.NewTicket{
		Title: r.Title, Body: r.Body, Status: tickets.Status(r.Status), Assignee: tickets.UserID(r.Assignee),
		Agent: specOf(r.Agent), AutoMerge: r.AutoMerge, Urgent: r.Urgent, UrgentReason: r.UrgentReason, Background: r.Background,
		Needs: r.Needs, Repos: r.Repos, BlockedOn: fromStrings[ident.TicketID](r.BlockedOn), Workflow: DecodeWorkflow(r.Workflow),
	}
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

func encodeDecision(d *tickets.DependentsDecision) *pb.DependentsDecision {
	if d == nil {
		return nil
	}
	return &pb.DependentsDecision{Choice: string(d.Choice), ReplaceWith: string(d.ReplaceWith), Expect: toStrings(d.Expect)}
}

func decodeDecision(d *pb.DependentsDecision) *tickets.DependentsDecision {
	if d == nil {
		return nil
	}
	return tickets.NewDependentsDecision(d.Choice, d.ReplaceWith, d.Expect)
}

func encodeDependents(e *tickets.DependentsError) *pb.CancelDependents {
	return &pb.CancelDependents{Ticket: string(e.Ticket), Choices: toStrings(e.Choices), Dependents: mapSlice(e.Dependents, func(d tickets.Dependent) *pb.Dependent {
		return &pb.Dependent{Ticket: encodeRef(d.Ticket), WaitsOn: string(d.WaitsOn)}
	})}
}

func decodeDependents(e *pb.CancelDependents) *tickets.DependentsError {
	return &tickets.DependentsError{Ticket: ident.TicketID(e.Ticket), Choices: fromStrings[tickets.DependentsChoice](e.Choices), Dependents: mapSlice(e.Dependents, func(d *pb.Dependent) tickets.Dependent {
		return tickets.Dependent{Ticket: decodeRef(d.Ticket), WaitsOn: ident.TicketID(d.WaitsOn)}
	})}
}

// EncodeChange and DecodeChange carry a tickets.TicketChange. The request's
// id, principal and ticket are the caller's to set.
func EncodeChange(c *tickets.TicketChange) *pb.UpdateTicketRequest {
	out := &pb.UpdateTicketRequest{
		Title: c.Title, Body: c.Body, Status: convertPtr[tickets.Status, string](c.Status), Agent: encodeSpec(c.Agent),
		AutoMerge: c.AutoMerge, Background: c.Background, Needs: encodeList(c.Needs), Repos: encodeList(c.Repos),
		IfStatus: convertPtr[tickets.Status, string](c.IfStatus), IfAgent: encodeSpec(c.IfAgent), IfVersion: c.IfVersion, Comment: c.Comment,
		Share: encodeShare(c.Share), IfShare: encodeShare(c.IfShare), WithChildren: c.WithChildren, Dependents: encodeDecision(c.Dependents),
	}
	if c.Urgent != nil {
		out.Urgent = &pb.UrgentChange{Urgent: c.Urgent.Urgent, Reason: c.Urgent.Reason}
	}
	if c.PutOff != nil {
		out.PutOff = &pb.PutOffChange{PutOff: c.PutOff.PutOff, Reason: c.PutOff.Reason}
	}
	return out
}

func DecodeChange(r *pb.UpdateTicketRequest) *tickets.TicketChange {
	out := &tickets.TicketChange{
		Title: r.Title, Body: r.Body, Status: convertPtr[string, tickets.Status](r.Status), Agent: decodeSpec(r.Agent),
		AutoMerge: r.AutoMerge, Background: r.Background, Needs: decodeList(r.Needs), Repos: decodeList(r.Repos),
		IfStatus: convertPtr[string, tickets.Status](r.IfStatus), IfAgent: decodeSpec(r.IfAgent), IfVersion: r.IfVersion, Comment: r.Comment,
		Share: decodeShare(r.Share), IfShare: decodeShare(r.IfShare), WithChildren: r.WithChildren, Dependents: decodeDecision(r.Dependents),
	}
	if r.Urgent != nil {
		out.Urgent = &tickets.UrgentChange{Urgent: r.Urgent.Urgent, Reason: r.Urgent.Reason}
	}
	if r.PutOff != nil {
		out.PutOff = &tickets.PutOffChange{PutOff: r.PutOff.PutOff, Reason: r.PutOff.Reason}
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

// actorKinds and actorKindsByText name the kinds; an unknown one is blank.
var actorKinds = map[tickets.ActorKind]string{tickets.ActorUser: "user", tickets.ActorAgent: "agent", tickets.ActorSystem: "system"}
var actorKindsByText = map[string]tickets.ActorKind{"user": tickets.ActorUser, "agent": tickets.ActorAgent, "system": tickets.ActorSystem}

// EncodeWorkflowActor and DecodeWorkflowActor carry a tickets.Actor.
func EncodeWorkflowActor(a tickets.Actor) *pb.WorkflowActor {
	return &pb.WorkflowActor{Kind: actorKinds[a.Kind], Agent: string(a.Agent)}
}

func DecodeWorkflowActor(a *pb.WorkflowActor) tickets.Actor {
	return tickets.Actor{Kind: actorKindsByText[a.GetKind()], Agent: ident.AgentID(a.GetAgent())}
}

func encodeWorkflowPRs(prs []tickets.PullRequest) []*pb.WorkflowPR {
	return mapSlice(prs, func(p tickets.PullRequest) *pb.WorkflowPR {
		return &pb.WorkflowPR{Id: p.ID, Head: p.Head, Merged: p.Merged, MergedHead: p.MergedHead, Closed: p.Closed}
	})
}

func decodeWorkflowPRs(prs []*pb.WorkflowPR) []tickets.PullRequest {
	return mapSlice(prs, func(p *pb.WorkflowPR) tickets.PullRequest {
		return tickets.PullRequest{ID: p.GetId(), Head: p.GetHead(), Merged: p.GetMerged(), MergedHead: p.GetMergedHead(), Closed: p.GetClosed()}
	})
}

// EncodeWorkflowContext and DecodeWorkflowContext carry a tickets.WorkflowCtx.
func EncodeWorkflowContext(c *tickets.WorkflowCtx) *pb.WorkflowContext {
	return &pb.WorkflowContext{
		Kind: string(c.Kind), Lead: string(c.Lead), Dev: string(c.Dev), Reviewer: string(c.Reviewer),
		Workers: toStrings(c.Workers), EverStarted: c.EverStarted, Prs: encodeWorkflowPRs(c.PRs),
		Approved: c.Approved, NoPrReason: c.NoPRReason, NoPr: c.NoPR,
		MergedWithoutReview: c.MergedWithoutReview, OpenChildren: toStrings(c.OpenChildren),
		ReviewPrompts: clampInt32(c.ReviewPrompts), ReviewPromptAgent: string(c.ReviewPromptAgent),
		ReviewAttempts: clampInt32(c.ReviewAttempts), ReviewAbandoned: c.ReviewAbandoned,
	}
}

func DecodeWorkflowContext(c *pb.WorkflowContext) tickets.WorkflowCtx {
	return tickets.WorkflowCtx{
		Kind: tickets.WorkflowKind(c.GetKind()), Lead: ident.AgentID(c.GetLead()),
		Dev: ident.AgentID(c.GetDev()), Reviewer: ident.AgentID(c.GetReviewer()),
		Workers: fromStrings[ident.AgentID](c.GetWorkers()), EverStarted: c.GetEverStarted(),
		PRs: decodeWorkflowPRs(c.GetPrs()), Approved: maps.Clone(c.GetApproved()), NoPRReason: c.GetNoPrReason(),
		NoPR: c.GetNoPr(), MergedWithoutReview: c.GetMergedWithoutReview(),
		OpenChildren:  fromStrings[ident.TicketID](c.GetOpenChildren()),
		ReviewPrompts: int(c.GetReviewPrompts()), ReviewPromptAgent: ident.AgentID(c.GetReviewPromptAgent()),
		ReviewAttempts: int(c.GetReviewAttempts()), ReviewAbandoned: c.GetReviewAbandoned(),
	}
}

// EncodeWorkflowEvent and DecodeWorkflowEvent carry a tickets.WorkflowEvent.
// An unknown event kind decodes to nil, which a change refuses.
func EncodeWorkflowEvent(ev tickets.WorkflowEvent) *pb.WorkflowEvent {
	if ev == nil {
		return nil
	}
	out := &pb.WorkflowEvent{Kind: ev.Kind().String(), Caller: EncodeWorkflowActor(ev.Caller())}
	switch e := ev.(type) {
	case tickets.WorkflowStartWork, tickets.WorkflowReviewerStart, tickets.WorkflowReopen:
	case tickets.WorkflowSubmit:
		out.Prs, out.NoPrReason = encodeWorkflowPRs(e.PRs), e.NoPRReason
		out.ReportedPr, out.CommitsOnBranch = e.ReportedPR, e.CommitsOnBranch
	case tickets.WorkflowApprove:
		out.Reviewed = e.Reviewed
	case tickets.WorkflowRequestChanges:
		out.Reason = e.Reason
	case tickets.WorkflowMarkDone:
		out.Reason = e.Reason
	case tickets.WorkflowCancel:
		out.WithChildren, out.Dependents = e.WithChildren, encodeDecision(e.Dependents)
	case tickets.WorkflowPRMerged:
		out.Pr, out.Head = e.PR, e.Head
	case tickets.WorkflowPRHeadMoved:
		out.Pr, out.Head = e.PR, e.Head
	case tickets.WorkflowPRClosed:
		out.Pr = e.PR
	case tickets.WorkflowAppoint:
		out.Role, out.Agent = string(e.Role), string(e.Agent)
	case tickets.WorkflowPROpened:
		out.Pr, out.Head = e.PR, e.Head
	case tickets.WorkflowReviewPrompt:
		out.Agent, out.Count = string(e.Agent), clampInt32(e.Count)
	case tickets.WorkflowReviewAbandon, tickets.WorkflowReviewAgain:
	}
	return out
}

func DecodeWorkflowEvent(e *pb.WorkflowEvent) tickets.WorkflowEvent {
	if e == nil {
		return nil
	}
	kind, ok := tickets.ParseWorkflowEventKind(e.GetKind())
	if !ok {
		return nil
	}
	base := tickets.WorkflowEventBase{Who: DecodeWorkflowActor(e.GetCaller())}
	var out tickets.WorkflowEvent
	switch kind {
	case tickets.WorkflowEventStartWork:
		out = tickets.WorkflowStartWork{WorkflowEventBase: base}
	case tickets.WorkflowEventSubmit:
		out = tickets.WorkflowSubmit{WorkflowEventBase: base, PRs: decodeWorkflowPRs(e.GetPrs()),
			NoPRReason: e.GetNoPrReason(), ReportedPR: e.GetReportedPr(), CommitsOnBranch: e.GetCommitsOnBranch()}
	case tickets.WorkflowEventMarkDone:
		out = tickets.WorkflowMarkDone{WorkflowEventBase: base, Reason: e.GetReason()}
	case tickets.WorkflowEventCancel:
		out = tickets.WorkflowCancel{WorkflowEventBase: base, WithChildren: e.GetWithChildren(), Dependents: decodeDecision(e.GetDependents())}
	case tickets.WorkflowEventReopen:
		out = tickets.WorkflowReopen{WorkflowEventBase: base}
	case tickets.WorkflowEventPRMerged, tickets.WorkflowEventPRHeadMoved, tickets.WorkflowEventPRClosed, tickets.WorkflowEventPROpened:
		return decodeWorkflowPREvent(kind, e, base)
	case tickets.WorkflowEventReviewerStart, tickets.WorkflowEventApprove, tickets.WorkflowEventRequestChanges,
		tickets.WorkflowEventReviewPrompt, tickets.WorkflowEventReviewAbandon, tickets.WorkflowEventReviewAgain:
		return decodeWorkflowReviewEvent(kind, e, base)
	case tickets.WorkflowEventAppoint:
		out = tickets.WorkflowAppoint{WorkflowEventBase: base, Role: tickets.Role(e.GetRole()), Agent: ident.AgentID(e.GetAgent())}
	}
	return out
}

func decodeWorkflowReviewEvent(kind tickets.WorkflowEventKind, e *pb.WorkflowEvent, base tickets.WorkflowEventBase) tickets.WorkflowEvent {
	switch kind {
	case tickets.WorkflowEventReviewerStart:
		return tickets.WorkflowReviewerStart{WorkflowEventBase: base}
	case tickets.WorkflowEventApprove:
		return tickets.WorkflowApprove{WorkflowEventBase: base, Reviewed: e.GetReviewed()}
	case tickets.WorkflowEventRequestChanges:
		return tickets.WorkflowRequestChanges{WorkflowEventBase: base, Reason: e.GetReason()}
	case tickets.WorkflowEventReviewPrompt:
		return tickets.WorkflowReviewPrompt{WorkflowEventBase: base, Agent: ident.AgentID(e.GetAgent()), Count: int(e.GetCount())}
	case tickets.WorkflowEventReviewAbandon:
		return tickets.WorkflowReviewAbandon{WorkflowEventBase: base}
	default:
		return tickets.WorkflowReviewAgain{WorkflowEventBase: base}
	}
}

func decodeWorkflowPREvent(kind tickets.WorkflowEventKind, e *pb.WorkflowEvent, base tickets.WorkflowEventBase) tickets.WorkflowEvent {
	switch kind {
	case tickets.WorkflowEventPRMerged:
		return tickets.WorkflowPRMerged{WorkflowEventBase: base, PR: e.GetPr(), Head: e.GetHead()}
	case tickets.WorkflowEventPRHeadMoved:
		return tickets.WorkflowPRHeadMoved{WorkflowEventBase: base, PR: e.GetPr(), Head: e.GetHead()}
	case tickets.WorkflowEventPRClosed:
		return tickets.WorkflowPRClosed{WorkflowEventBase: base, PR: e.GetPr()}
	default:
		return tickets.WorkflowPROpened{WorkflowEventBase: base, PR: e.GetPr(), Head: e.GetHead()}
	}
}

// EncodeWorkflowMessage and DecodeWorkflowMessage carry a stored message.
func EncodeWorkflowMessage(m *tickets.WorkflowMessage) *pb.WorkflowMessage {
	return &pb.WorkflowMessage{
		Id: m.ID, Ticket: string(m.Ticket), Kind: m.Kind, Body: m.Body, Stage: string(m.Stage),
		Event: m.Event.String(), CreatedAt: encodeTime(m.CreatedAt),
	}
}

func DecodeWorkflowMessage(m *pb.WorkflowMessage) *tickets.WorkflowMessage {
	event, _ := tickets.ParseWorkflowEventKind(m.GetEvent())
	return &tickets.WorkflowMessage{
		ID: m.GetId(), Ticket: ident.TicketID(m.GetTicket()), Kind: m.GetKind(), Body: m.GetBody(),
		Stage: tickets.Stage(m.GetStage()), Event: event, CreatedAt: decodeTime(m.GetCreatedAt()),
	}
}

// EncodeWorkflow and DecodeWorkflow carry a tickets.Workflow.
func EncodeWorkflow(w *tickets.Workflow) *pb.Workflow {
	if w == nil {
		return nil
	}
	return &pb.Workflow{
		Ticket: string(w.Ticket), Stage: string(w.Stage), Ctx: EncodeWorkflowContext(&w.Ctx),
		Parent: string(w.Parent), Epic: string(w.Epic),
		Messages:  mapSlice(w.Messages, func(m tickets.WorkflowMessage) *pb.WorkflowMessage { return EncodeWorkflowMessage(&m) }),
		CreatedAt: encodeTime(w.CreatedAt), UpdatedAt: encodeTime(w.UpdatedAt),
		DeliveredMessageId: w.DeliveredMessageID, AppliedEffects: w.AppliedEffects,
	}
}

func DecodeWorkflow(w *pb.Workflow) *tickets.Workflow {
	if w == nil {
		return nil
	}
	return &tickets.Workflow{
		Ticket: ident.TicketID(w.GetTicket()), Stage: tickets.Stage(w.GetStage()),
		Ctx: DecodeWorkflowContext(w.GetCtx()), Parent: ident.TicketID(w.GetParent()), Epic: ident.TicketID(w.GetEpic()),
		Messages:  mapSlice(w.GetMessages(), func(m *pb.WorkflowMessage) tickets.WorkflowMessage { return *DecodeWorkflowMessage(m) }),
		CreatedAt: decodeTime(w.GetCreatedAt()), UpdatedAt: decodeTime(w.GetUpdatedAt()),
		DeliveredMessageID: w.GetDeliveredMessageId(), AppliedEffects: w.GetAppliedEffects(),
	}
}

func EncodeWorkflows(ws []*tickets.Workflow) []*pb.Workflow { return mapSlice(ws, EncodeWorkflow) }

func DecodeWorkflows(ws []*pb.Workflow) []*tickets.Workflow { return mapSlice(ws, DecodeWorkflow) }

// EncodeWorkflowChange and DecodeWorkflowChange carry a tickets.WorkflowChange.
func EncodeWorkflowChange(ch *tickets.WorkflowChange) *pb.WorkflowChange {
	if ch == nil {
		return nil
	}
	out := &pb.WorkflowChange{Event: EncodeWorkflowEvent(ch.Event)}
	if m := ch.Message; m != nil {
		out.Message = &pb.WorkflowMessage{Kind: m.Kind, Body: m.Body}
	}
	return out
}

func DecodeWorkflowChange(ch *pb.WorkflowChange) *tickets.WorkflowChange {
	if ch == nil {
		return &tickets.WorkflowChange{}
	}
	out := &tickets.WorkflowChange{Event: DecodeWorkflowEvent(ch.GetEvent())}
	if m := ch.GetMessage(); m != nil {
		out.Message = &tickets.NewWorkflowMessage{Kind: m.GetKind(), Body: m.GetBody()}
	}
	return out
}

// EncodeWorkflowResult and DecodeWorkflowResult carry a tickets.WorkflowResult.
func EncodeWorkflowResult(r *tickets.WorkflowResult) *pb.WorkflowResult {
	return &pb.WorkflowResult{Workflow: EncodeWorkflow(r.Workflow), Effects: toStrings(r.Effects)}
}

func DecodeWorkflowResult(r *pb.WorkflowResult) *tickets.WorkflowResult {
	if r == nil {
		return nil
	}
	return &tickets.WorkflowResult{Workflow: DecodeWorkflow(r.GetWorkflow()), Effects: fromStrings[tickets.Effect](r.GetEffects())}
}
