package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// ticketService is what the ticket routes use of ticketsvc.Service, which
// owns slop-bot's rules over the ticketing system's.
type ticketService interface {
	Create(ctx context.Context, by ident.Principal, nt *tickets.NewTicket, filing *ticketsvc.Filing) (*tickets.Ticket, error)
	List(ctx context.Context, q *tickets.Query) ([]*tickets.Ticket, error)
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, *tickets.BlockerSet, error)
	Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange, spec *ticketsvc.SpecChange) (*tickets.Ticket, error)
	Assign(ctx context.Context, by ident.Principal, id ident.TicketID, assignee string) (*tickets.Ticket, error)
	Comment(ctx context.Context, by ident.Principal, id ident.TicketID, body string) (*tickets.Comment, error)
	Delete(ctx context.Context, by ident.Principal, id ident.TicketID) (string, error)
	AddBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error)
	RemoveBlocker(ctx context.Context, by ident.Principal, ticket, blocker ident.TicketID) (*tickets.BlockerChange, error)
	User(id string) tickets.UserID
}

// reviewRefresher looks a ticket's reviews up now (reviews.Service).
type reviewRefresher interface {
	Refresh(ctx context.Context, ticket ident.TicketID) []state.Review
}

// mover moves a started ticket to another harness, or off this host
// (agents.Manager).
type mover interface {
	Move(ctx context.Context, p ident.Principal, req *agents.MoveRequest) (*agents.Moved, error)
	MoveOffHost(ctx context.Context, p ident.Principal, req *agents.HostMoveRequest) (*api.MovedOffHost, error)
}

// harnessHistory is the agents a ticket has had (state.Agents).
type harnessHistory interface {
	ForTicket(ctx context.Context, ticket ident.TicketID) ([]*state.Agent, error)
}

// debtLinks is what filing and reading a ticket use of debt.Service: the
// debt items a ticket pays down.
type debtLinks interface {
	PayDown(ctx context.Context, ids []int64, file func() (*tickets.Ticket, error)) (*tickets.Ticket, error)
	PaidDownBy(ctx context.Context, ticket ident.TicketID) ([]state.Debt, error)
}

type workflowSessionStore interface {
	ForTicket(ctx context.Context, ticket ident.TicketID) (map[ident.AgentID]string, error)
}

// ticketNotifier passes human comments/edits on to the ticket's live agent.
type ticketNotifier interface {
	NoticeComment(ctx context.Context, from ident.Principal, id ident.TicketID, body string)
	NoticeChange(ctx context.Context, from ident.Principal, id ident.TicketID, what string)
}

// ticketDecider applies a person's review decision to the workflow.
type ticketDecider interface {
	Decide(ctx context.Context, by ident.Principal, id ident.TicketID, action, comment string, reviewed map[string]string) error
}

// ticketImages are the images uploaded to tickets (artifact.Store).
type ticketImages interface {
	DropTicket(ctx context.Context, id ident.TicketID) error
}

// sharer publishes tickets as GitHub issues (sharing.Service).
type sharer interface {
	Preview(ctx context.Context, by ident.Principal, id ident.TicketID, req *sharing.Request) (*sharing.Preview, error)
	Share(ctx context.Context, by ident.Principal, id ident.TicketID, req *sharing.Request) (*sharing.Result, error)
	Unshare(ctx context.Context, by ident.Principal, id ident.TicketID) (tickets.Share, error)
	Problem(ctx context.Context, t *tickets.Ticket) string
}

// ticketRoutes is the ticket API: a thin layer over the service.
type ticketRoutes struct {
	svc              ticketService
	views            *views
	reviews          reviewRefresher
	mover            mover
	history          harnessHistory
	debt             debtLinks
	flow             *teamflow.Membership
	workflowSessions workflowSessionStore
	cfg              interface{ Current() *config.Config }
	notify           ticketNotifier
	decider          ticketDecider
	images           ticketImages
	sharing          sharer
	logger           *slog.Logger
	audits           interface {
		CheckPaydown(context.Context, ident.TicketID, bool) (bool, error)
	}
}

func (tr *ticketRoutes) register(s *control.Server) {
	control.Handle(s, api.CreateTicketRoute, tr.create)
	control.Handle(s, api.ListTicketsRoute, tr.list)
	control.Handle(s, api.GetTicketRoute, tr.get)
	control.Handle(s, api.UpdateTicketRoute, tr.update)
	control.Handle(s, api.DeleteTicketRoute, tr.delete)
	control.Handle(s, api.AssignRoute, tr.assign)
	control.Handle(s, api.CommentRoute, tr.comment)
	control.Handle(s, api.ReviewDecisionRoute, tr.decide)
	control.Handle(s, api.AddBlockerRoute, tr.addBlocker)
	control.Handle(s, api.RemoveBlockerRoute, tr.removeBlocker)
	control.Handle(s, api.RefreshReviewsRoute, tr.refreshReviews)
	control.Handle(s, api.MoveTicketRoute, tr.move)
	control.Handle(s, api.PreviewShareRoute, tr.previewShare)
	control.Handle(s, api.ShareRoute, tr.share)
	control.Handle(s, api.UnshareRoute, tr.unshare)
	control.Handle(s, api.MoveOffHostRoute, tr.moveOffHost)
}

func ticketID(r *control.Request) ident.TicketID { return ident.TicketID(r.PathValue("id")) }

// create files the ticket; one naming debt items it pays down is filed
// through the debt log, which links them.
func (tr *ticketRoutes) create(r *control.Request, in *api.NewTicket) (*api.Ticket, error) {
	// A human task starts dev-ready (open); an agent-filed workflow task stays
	// preparing (the ticketing rules require it) and is advanced to in_progress
	// when its dev role starts.
	if in.Status == "" && in.Kind == "task" && r.By.IsUser() &&
		tr.flow != nil && tr.cfg != nil && tr.cfg.Current().Workflow.Enabled {
		in.Status = "open"
	}
	// A person's ticket takes the installation's AutoMerge default when the
	// request leaves it unset; an explicit true/false wins and agent filings
	// keep inheriting their parent's value.
	if in.AutoMerge == nil && r.By.IsUser() {
		autoMerge := false
		if tr.cfg != nil {
			autoMerge = tr.cfg.Current().AutoMergeDefault
		}
		in.AutoMerge = &autoMerge
	}
	wf := tr.newWorkflow(r, in.Kind, in.Parent)
	file := func() (*tickets.Ticket, error) {
		// PayDown serialises link validation, the cap check and creation.
		filing := &ticketsvc.Filing{Assign: in.Assign}
		if !r.By.IsUser() {
			var err error
			filing.AuditPaydown, err = tr.audits.CheckPaydown(r.Context(), r.By.Ticket, len(in.Debt) > 0)
			if err != nil {
				return nil, err
			}
		}
		nt := newTicketFrom(in)
		nt.Workflow = wf
		return tr.svc.Create(r.Context(), r.By, nt, filing)
	}
	var t *tickets.Ticket
	var err error
	if len(in.Debt) > 0 {
		t, err = tr.debt.PayDown(r.Context(), in.Debt, file)
	} else {
		t, err = file()
	}
	if err != nil {
		return nil, err
	}
	if err := tr.ensureCreatedWorkflow(r.Context(), t, wf); err != nil {
		return nil, err
	}
	out := tr.views.ticket(t)
	one := []api.Ticket{*out}
	tr.views.withWorkflow(r.Context(), one)
	return &one[0], nil
}

// ensureCreatedWorkflow makes sure a ticket filed with a workflow row has it.
// A current server writes it inside Create; an older slop-tickets ignores the
// field, so read it back and file it with EnsureWorkflow (as the user) to
// avoid a rowless ticket. A failed fallback fails the request clearly rather
// than returning a ticket without its row.
func (tr *ticketRoutes) ensureCreatedWorkflow(ctx context.Context, t *tickets.Ticket, wf *tickets.Workflow) error {
	if wf == nil {
		return nil
	}
	got, err := tr.flow.Of(ctx, t.ID)
	if err != nil {
		return err
	}
	if got != nil {
		return nil
	}
	w := *wf
	w.Ticket = t.ID
	if _, err := tr.flow.Ensure(ctx, &w); err != nil {
		return fmt.Errorf("tickets: ticket %s was filed without its workflow row; upgrade slop-tickets: %w", t.ID, err)
	}
	return nil
}

// newWorkflow is the workflow row filed with a ticket when the workflow is
// on: a human's ticket is a lead intake epic, an agent's filing a dev task
// under the agent's ticket (its parent, set by the ticketing system). The
// ticketing system writes it in the same call as the ticket, so the
// scheduler never sees a task without its row.
func (tr *ticketRoutes) newWorkflow(r *control.Request, kind, parent string) *tickets.Workflow {
	if tr.flow == nil || tr.cfg == nil || !tr.cfg.Current().Workflow.Enabled {
		return nil
	}
	workflowKind := workflowKindFor(r.By, kind)
	par, epic, lead := tr.workflowLinks(r, r.By, parent)
	wf := &tickets.Workflow{
		Stage: tickets.StageLeadIntake, Parent: par, Epic: epic,
		Ctx: tickets.WorkflowCtx{Kind: workflowKind, Lead: lead},
	}
	if workflowKind == tickets.WorkflowTask {
		wf.Stage = tickets.StageDevReady
	}
	return wf
}

func workflowKindFor(by ident.Principal, kind string) tickets.WorkflowKind {
	if k := tickets.WorkflowKind(kind); k != "" {
		return k
	}
	if by.IsUser() {
		return tickets.WorkflowEpic
	}
	return tickets.WorkflowTask
}

func (tr *ticketRoutes) workflowLinks(r *control.Request, by ident.Principal, parent string) (par, epic ident.TicketID, lead ident.AgentID) {
	par = ident.TicketID(parent)
	if !by.IsUser() && by.Ticket != "" {
		par, epic = by.Ticket, by.Ticket
	}
	if par == "" {
		return par, epic, ""
	}
	if p, err := tr.flow.Of(r.Context(), par); err == nil && p != nil {
		lead = p.Ctx.Lead
		if epic == "" {
			epic = p.Epic
			if epic == "" {
				epic = par
			}
		}
	}
	return par, epic, lead
}

func (tr *ticketRoutes) list(r *control.Request, _ *api.None) (*[]api.Ticket, error) {
	q := &tickets.Query{}
	for _, s := range r.URL.Query()["status"] {
		for _, one := range strings.Split(s, ",") {
			q.Statuses = append(q.Statuses, tickets.Status(one))
		}
	}
	if a, ok := r.URL.Query()["assignee"]; ok {
		id := tr.svc.User(a[0])
		q.Assignee = &id
	}
	ts, err := tr.svc.List(r.Context(), q)
	if err != nil {
		return nil, err
	}
	out := tr.views.tickets(ts)
	tr.views.withReviews(r.Context(), *out)
	tr.views.withWorkflow(r.Context(), *out)
	return out, nil
}

func (tr *ticketRoutes) get(r *control.Request, _ *api.None) (*api.Ticket, error) {
	out, err := tr.detail(r.Context(), ticketID(r))
	if err != nil {
		return nil, err
	}
	if runs, err := tr.history.ForTicket(r.Context(), ident.TicketID(out.ID)); err == nil {
		roles, fallback := tr.harnessRoles(r.Context(), ident.TicketID(out.ID))
		out.Harnesses = apiHarnessRuns(runs, roles, fallback)
	}
	return out, nil
}

func (tr *ticketRoutes) detail(ctx context.Context, id ident.TicketID) (*api.Ticket, error) {
	t, bs, err := tr.svc.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	out := tr.views.ticket(t)
	out.Blockers = &api.Blockers{BlockedBy: apiEdges(bs.BlockedBy), Blocks: apiEdges(bs.Blocks)}
	// Extra, as the reviews are: a read that can't have it still shows the
	// ticket.
	if runs, err := tr.history.ForTicket(ctx, t.ID); err == nil {
		roles, fallback := tr.harnessRoles(ctx, t.ID)
		out.Harnesses = apiHarnessRuns(runs, roles, fallback)
		out.StoppedAgent = tr.stoppedAgent(t, runs)
	}
	if out.Share != nil {
		out.Share.Problem = tr.sharing.Problem(ctx, t)
	}
	if ds, err := tr.debt.PaidDownBy(ctx, t.ID); err == nil && len(ds) > 0 {
		out.Debt = apiDebts(ds)
	}
	one := []api.Ticket{*out}
	tr.views.withReviews(ctx, one)
	tr.views.withWorkflow(ctx, one)
	return &one[0], nil
}

// stoppedAgent is t's live agent among runs when t isn't slop-bot's user's,
// which stops it; "" for none.
func (tr *ticketRoutes) stoppedAgent(t *tickets.Ticket, runs []*state.Agent) string {
	if t.Status.Terminal() || t.AssigneeID == tr.svc.User(ticketsvc.Me) {
		return ""
	}
	for _, a := range runs {
		if a.EndedAt == nil {
			return string(a.ID)
		}
	}
	return ""
}

// checkChange refuses what the service would take but not keep.
func (tr *ticketRoutes) checkChange(in *api.TicketChange) error {
	if tr.cfg != nil && tr.cfg.Current().Ticketing.System == "github" && (in.Title != nil || in.Body != nil) {
		return fmt.Errorf("%w: a ticket linked to a GitHub issue takes its title and description from GitHub; edit the issue there", tickets.ErrInvalid)
	}
	if in.Urgent == nil && in.UrgentReason != "" {
		return fmt.Errorf("%w: an urgent reason needs urgent set with it", tickets.ErrInvalid)
	}
	return nil
}

func (tr *ticketRoutes) update(r *control.Request, in *api.TicketChange) (*api.Ticket, error) {
	if err := tr.checkChange(in); err != nil {
		return nil, err
	}
	ch, spec := ticketChangeFrom(in)
	t, err := tr.applyTicketChange(r, ticketID(r), ch, spec)
	if err != nil {
		return nil, tellDependents(err)
	}
	if tr.notify != nil && r.By.IsUser() {
		tr.notify.NoticeChange(r.Context(), r.By, t.ID, changeSummary(ch))
	}
	out := tr.views.ticket(t)
	one := []api.Ticket{*out}
	tr.views.withWorkflow(r.Context(), one)
	return &one[0], nil
}

func (tr *ticketRoutes) applyTicketChange(r *control.Request, id ident.TicketID, ch *tickets.TicketChange, spec *ticketsvc.SpecChange) (*tickets.Ticket, error) {
	return tr.svc.Update(r.Context(), r.By, id, ch, spec)
}

func (tr *ticketRoutes) delete(r *control.Request, _ *api.None) (*api.TicketDeleted, error) {
	id := ticketID(r)
	note, err := tr.svc.Delete(r.Context(), r.By, id)
	if err != nil {
		return nil, err
	}
	// The ticket is gone either way: images left behind only take up space.
	if err := tr.images.DropTicket(context.WithoutCancel(r.Context()), id); err != nil {
		tr.logger.Warn("tickets: deleting a ticket's images", "ticket", id, "err", err)
	}
	return &api.TicketDeleted{Note: note}, nil
}

func (tr *ticketRoutes) previewShare(r *control.Request, in *api.ShareRequest) (*api.SharePreview, error) {
	p, err := tr.sharing.Preview(r.Context(), r.By, ticketID(r), &sharing.Request{Issue: in.Issue, PrivateRepo: in.PrivateRepo})
	if err != nil {
		return nil, err
	}
	return &api.SharePreview{
		Project: p.Project, Private: p.Private, Issue: p.Issue, IssueTitle: p.IssueTitle,
		Title: p.Title, Body: p.Body, Comment: p.Comment, Notes: p.Notes, Approval: p.Approval,
	}, nil
}

func (tr *ticketRoutes) share(r *control.Request, in *api.ApprovedShare) (*api.Shared, error) {
	res, err := tr.sharing.Share(r.Context(), r.By, ticketID(r),
		&sharing.Request{Issue: in.Issue, PrivateRepo: in.PrivateRepo, Approval: in.Approval})
	if err != nil {
		return nil, err
	}
	return &api.Shared{Share: *tr.views.share(&res.Share), Pending: res.Pending}, nil
}

func (tr *ticketRoutes) unshare(r *control.Request, _ *api.None) (*api.Unshared, error) {
	was, err := tr.sharing.Unshare(r.Context(), r.By, ticketID(r))
	if err != nil {
		return nil, err
	}
	return &api.Unshared{Was: tr.views.share(&was)}, nil
}

func (tr *ticketRoutes) assign(r *control.Request, in *api.Assign) (*api.Ticket, error) {
	t, err := tr.svc.Assign(r.Context(), r.By, ticketID(r), in.Assignee)
	if err != nil {
		return nil, err
	}
	return tr.views.ticket(t), nil
}

func (tr *ticketRoutes) comment(r *control.Request, in *api.NewComment) (*api.Comment, error) {
	c, err := tr.svc.Comment(r.Context(), r.By, ticketID(r), in.Body)
	if err != nil {
		return nil, err
	}
	if tr.notify != nil {
		tr.notify.NoticeComment(r.Context(), r.By, ticketID(r), in.Body)
	}
	return apiComment(c), nil
}

func (tr *ticketRoutes) decide(r *control.Request, in *api.ReviewDecision) (*api.Ticket, error) {
	if tr.decider == nil {
		return nil, fmt.Errorf("%w: workflow decisions are unavailable", tickets.ErrInvalid)
	}
	id := ticketID(r)
	if err := tr.decider.Decide(r.Context(), r.By, id, in.Action, in.Comment, in.Reviewed); err != nil {
		return nil, err
	}
	t, _, err := tr.svc.Get(r.Context(), id)
	if err != nil {
		return nil, err
	}
	out := tr.views.ticket(t)
	one := []api.Ticket{*out}
	tr.views.withWorkflow(r.Context(), one)
	return &one[0], nil
}

func (tr *ticketRoutes) addBlocker(r *control.Request, in *api.NewBlocker) (*api.BlockerChange, error) {
	return tr.blockerChange(tr.svc.AddBlocker(r.Context(), r.By, ticketID(r), ident.TicketID(in.On)))
}

func (tr *ticketRoutes) removeBlocker(r *control.Request, _ *api.None) (*api.BlockerChange, error) {
	return tr.blockerChange(tr.svc.RemoveBlocker(r.Context(), r.By, ticketID(r), ident.TicketID(r.PathValue("blocker"))))
}

func (tr *ticketRoutes) blockerChange(ch *tickets.BlockerChange, err error) (*api.BlockerChange, error) {
	if err != nil {
		return nil, err
	}
	return &api.BlockerChange{Ticket: *tr.views.ticket(ch.Ticket), Changed: ch.Changed}, nil
}

func (tr *ticketRoutes) refreshReviews(r *control.Request, _ *api.None) (*[]api.Review, error) {
	id := ticketID(r)
	if _, _, err := tr.svc.Get(r.Context(), id); err != nil {
		return nil, err
	}
	out := apiReviews(tr.reviews.Refresh(r.Context(), id))
	if out == nil {
		out = []api.Review{}
	}
	return &out, nil
}

func (tr *ticketRoutes) move(r *control.Request, in *api.AgentSpec) (*api.MovedTicket, error) {
	m, err := tr.mover.Move(r.Context(), r.By, &agents.MoveRequest{
		Ticket: ticketID(r), Spec: tickets.AgentSpec{Harness: in.Harness, Model: in.Model, Effort: in.Effort}, Why: "moved by the user",
	})
	if err != nil {
		return nil, err
	}
	return &api.MovedTicket{Agent: string(m.Agent), From: m.From, To: apiSpec(m.To)}, nil
}

func (tr *ticketRoutes) moveOffHost(r *control.Request, in *api.MoveOffHost) (*api.MovedOffHost, error) {
	return tr.mover.MoveOffHost(r.Context(), r.By, &agents.HostMoveRequest{Ticket: ticketID(r), WIP: in.WIP})
}

func changeSummary(ch *tickets.TicketChange) string {
	var what []string
	if ch.Title != nil {
		what = append(what, "title")
	}
	if ch.Body != nil {
		what = append(what, "body")
	}
	if ch.Status != nil {
		what = append(what, "status -> "+string(*ch.Status))
	}
	if len(what) == 0 {
		return ""
	}
	return strings.Join(what, ", ")
}

// harnessRoles resolves each agent's workflow role from the session table,
// with the workflow row's dev/review agent ids and current role as a
// fallback for sessions spawned before roles were recorded.
func (tr *ticketRoutes) harnessRoles(ctx context.Context, id ident.TicketID) (map[ident.AgentID]string, string) {
	roles := map[ident.AgentID]string{}
	if tr.workflowSessions != nil {
		if got, err := tr.workflowSessions.ForTicket(ctx, id); err == nil {
			roles = got
		}
	}
	if !tr.views.showsWorkflow() {
		return roles, ""
	}
	wf, err := tr.views.workflow.Of(ctx, id)
	if err != nil || wf == nil {
		return roles, ""
	}
	for agent, role := range map[ident.AgentID]string{wf.Ctx.Lead: teamflow.RoleLead, wf.Ctx.Dev: teamflow.RoleDev, wf.Ctx.Reviewer: teamflow.RoleReview} {
		if agent != "" && roles[agent] == "" {
			roles[agent] = role
		}
	}
	return roles, teamflow.RoleFor(wf)
}
