package daemon

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// This file is the one conversion layer between the domain's types (state,
// tickets, agents, worktree) and the API's: the routes speak api, the
// services the domain, and only these functions know both.

// views renders tickets, which needs the service: a ticket shows whether
// its spec can run on this machine.
type views struct {
	svc *ticketsvc.Service
	// reviews are tickets' stored reviews, nil for none.
	reviews reviewStore
	// workflow reads ticketing's workflow rows, nil when not wired.
	workflow workflowStore
	// githubProjects maps a ticket's repo prefix to owner/repo when the
	// GitHub ticketing backend is active.
	githubProjects map[string]string
	machine        ident.MachineID
}

// workflowStore is the part of teamflow a ticket read uses.
type workflowStore interface {
	Of(ctx context.Context, id ident.TicketID) (*tickets.Workflow, error)
	ReadRows(ctx context.Context, includeFinished bool) (*teamflow.Rows, error)
}

// reviewStore is the reviews a ticket read shows (state.Reviews).
type reviewStore interface {
	ForTickets(ctx context.Context, tickets []ident.TicketID) (map[ident.TicketID][]state.Review, error)
}

// withReviews adds each ticket's stored reviews. They are extra: a read
// that can't have them still shows the tickets.
func (v *views) withReviews(ctx context.Context, ts []api.Ticket) {
	if v.reviews == nil || len(ts) == 0 {
		return
	}
	ids := make([]ident.TicketID, len(ts))
	for i := range ts {
		ids[i] = ident.TicketID(ts[i].ID)
	}
	byTicket, err := v.reviews.ForTickets(ctx, ids)
	if err != nil {
		return
	}
	for i := range ts {
		ts[i].Reviews = apiReviews(byTicket[ident.TicketID(ts[i].ID)])
	}
}

func apiReviews(rs []state.Review) []api.Review {
	if len(rs) == 0 {
		return nil
	}
	out := make([]api.Review, 0, len(rs))
	for _, r := range rs {
		out = append(out, api.Review{Repo: r.Repo, URL: r.URL, Number: r.Number, State: r.State, Branch: r.Branch, CheckedAt: r.CheckedAt})
	}
	return out
}

// withWorkflow adds each ticket's workflow row, when there is one, and the
// GitHub issue it comes from. Extra, as the reviews are: a read that can't
// have them still shows the tickets.
func (v *views) withWorkflow(ctx context.Context, ts []api.Ticket) {
	v.withGitHubIssues(ts)
	if v.workflow == nil {
		return
	}
	rows, err := v.workflow.ReadRows(ctx, true)
	if err != nil {
		return
	}
	for i := range ts {
		wf := rows.Of(ident.TicketID(ts[i].ID))
		if wf == nil {
			continue
		}
		ts[i].Workflow = apiWorkflow(wf)
	}
}

func apiWorkflow(wf *tickets.Workflow) *api.Workflow {
	if wf == nil {
		return nil
	}
	out := &api.Workflow{
		Kind: string(wf.Ctx.Kind), Role: teamflow.RoleFor(wf), Stage: string(wf.Stage),
		EpicID: string(wf.Epic), Parent: string(wf.Parent),
	}
	if out.EpicID == "" {
		out.EpicID = out.Parent
	}
	for _, id := range wf.Ctx.OpenChildren {
		out.OpenChildren = append(out.OpenChildren, string(id))
	}
	for _, p := range wf.Ctx.PRs {
		out.PRs = append(out.PRs, api.WorkflowPR{ID: p.ID, Head: p.Head, MergedHead: p.MergedHead, Merged: p.Merged, Closed: p.Closed})
		if out.PR == "" && !p.Merged && !p.Closed {
			out.PR = p.ID
		}
	}
	if out.PR == "" && len(wf.Ctx.PRs) > 0 {
		out.PR = wf.Ctx.PRs[0].ID
	}
	return out
}

func (v *views) showsWorkflow() bool { return v.workflow != nil }

func (v *views) withGitHubIssues(ts []api.Ticket) {
	if len(v.githubProjects) == 0 {
		return
	}
	for i := range ts {
		repo, num, ok := strings.Cut(ts[i].ID, ":")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		issue := &api.GitHubIssue{Repo: repo, Number: n}
		if project := v.githubProjects[repo]; project != "" {
			issue.Repo = project
			issue.URL = fmt.Sprintf("https://github.com/%s/issues/%d", project, n)
		}
		ts[i].GitHubIssue = issue
	}
}

func (v *views) ticket(t *tickets.Ticket) *api.Ticket {
	out := apiTicket(t)
	if err := v.svc.SpecError(t); err != nil {
		out.SpecError = err.Error()
	}
	out.UnmetNeeds, out.WorkedOn = v.svc.UnmetNeeds(t), v.svc.WorkedOn(t)
	out.Share = v.share(&t.Share)
	return &out
}

func (v *views) share(s *tickets.Share) *api.Share {
	if !s.Shared() {
		return nil
	}
	out := &api.Share{Project: s.Project, Issue: s.Issue, Elsewhere: s.Machine != v.machine}
	if s.Issue != 0 {
		out.URL = sharing.IssueURL(s.Project, s.Issue)
	}
	return out
}

func (v *views) tickets(ts []*tickets.Ticket) *[]api.Ticket {
	out := make([]api.Ticket, 0, len(ts))
	for _, t := range ts {
		out = append(out, *v.ticket(t))
	}
	return &out
}

func apiPrincipal(p ident.Principal) api.Principal {
	if p.IsUser() {
		return api.Principal{Kind: "user"}
	}
	return api.Principal{Kind: "agent", Agent: string(p.Agent), Ticket: string(p.Ticket)}
}

func apiRef(r tickets.TicketRef) api.TicketRef {
	return api.TicketRef{ID: string(r.ID), Title: r.Title, Status: string(r.Status)}
}

func apiHarnessRuns(as []*state.Agent, roles map[ident.AgentID]string, fallbackRole string) []api.HarnessRun {
	if len(as) == 0 {
		return nil
	}
	out := make([]api.HarnessRun, 0, len(as))
	for _, a := range as {
		role := roles[a.ID]
		if role == "" {
			role = fallbackRole
		}
		out = append(out, api.HarnessRun{
			Agent: string(a.ID), Role: role, Spec: api.AgentSpec{Harness: a.Harness, Model: a.Model, Effort: a.Effort},
			State: string(a.State), Started: a.CreatedAt, Ended: a.EndedAt, MovedTo: a.MovedTo.Harness,
		})
	}
	return out
}

func apiSpec(s tickets.AgentSpec) api.AgentSpec {
	return api.AgentSpec{Harness: s.Harness, Model: s.Model, Effort: s.Effort}
}

func apiComment(c *tickets.Comment) *api.Comment {
	return &api.Comment{ID: c.ID, Author: apiPrincipal(c.Author), Body: c.Body, CreatedAt: c.CreatedAt}
}

func apiTicket(t *tickets.Ticket) api.Ticket {
	out := api.Ticket{
		Version: t.Version,
		ID:      string(t.ID), Title: t.Title, Body: t.Body, Status: string(t.Status),
		Assignee: string(t.AssigneeID), Agent: apiSpec(t.Agent), AutoMerge: t.AutoMerge,
		Urgent: t.Urgent, UrgentReason: t.UrgentReason, Background: t.Background,
		PutOff: t.PutOff, PutOffReason: t.PutOffReason, Needs: t.Needs, CreatedBy: apiPrincipal(t.CreatedBy),
		Parent: string(t.Parent), Repos: t.Repos, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	if t.Status == tickets.StatusDiscussion {
		out.Discussion = agents.DiscussionDecision(t.Comments)
	}
	for _, b := range t.BlockedBy {
		out.BlockedBy = append(out.BlockedBy, apiRef(b))
	}
	for i := range t.Comments {
		out.Comments = append(out.Comments, *apiComment(&t.Comments[i]))
	}
	return out
}

func apiEdges(edges []tickets.BlockerEdge) []api.BlockerEdge {
	out := make([]api.BlockerEdge, 0, len(edges))
	for _, e := range edges {
		out = append(out, api.BlockerEdge{Ticket: apiRef(e.Ticket), AddedBy: apiPrincipal(e.AddedBy)})
	}
	return out
}

func newTicketFrom(in *api.NewTicket) *tickets.NewTicket {
	autoMerge := false
	if in.AutoMerge != nil {
		autoMerge = *in.AutoMerge
	}
	nt := &tickets.NewTicket{
		Title: in.Title, Body: in.Body, Status: tickets.Status(in.Status),
		Agent:     tickets.AgentSpec{Harness: in.Agent.Harness, Model: in.Agent.Model, Effort: in.Agent.Effort},
		AutoMerge: autoMerge, Urgent: in.Urgent, UrgentReason: in.UrgentReason, Repos: in.Repos,
		Background: in.Background || len(in.Debt) > 0, Needs: in.Needs,
	}
	for _, b := range in.BlockedOn {
		nt.BlockedOn = append(nt.BlockedOn, ident.TicketID(b))
	}
	return nt
}

func ticketChangeFrom(in *api.TicketChange) (*tickets.TicketChange, *ticketsvc.SpecChange) {
	ch := &tickets.TicketChange{Title: in.Title, Body: in.Body, WithChildren: in.WithChildren, AutoMerge: in.AutoMerge, Repos: in.Repos, Background: in.Background, Needs: in.Needs, Comment: in.Comment}
	if d := in.Dependents; d != nil {
		ch.Dependents = &tickets.DependentsDecision{Choice: tickets.DependentsChoice(d.Choice), ReplaceWith: ident.TicketID(d.ReplaceWith)}
		for _, id := range d.Expect {
			ch.Dependents.Expect = append(ch.Dependents.Expect, ident.TicketID(id))
		}
	}
	if in.Status != nil {
		st := tickets.Status(*in.Status)
		ch.Status = &st
	}
	if in.Urgent != nil {
		ch.Urgent = &tickets.UrgentChange{Urgent: *in.Urgent, Reason: in.UrgentReason}
	}
	if in.PutOff != nil {
		ch.PutOff = &tickets.PutOffChange{PutOff: *in.PutOff, Reason: in.PutOffReason}
	}
	if in.Agent == nil {
		return ch, nil
	}
	return ch, &ticketsvc.SpecChange{Harness: in.Agent.Harness, Model: in.Agent.Model, Effort: in.Agent.Effort}
}

// tellDependents is err with what a refused cancellation needs a decision
// about, for the caller to be told.
func tellDependents(err error) error {
	refused := (*tickets.DependentsError)(nil)
	if !errors.As(err, &refused) {
		return err
	}
	out := &api.CancelDependents{Ticket: string(refused.Ticket)}
	for _, d := range refused.Dependents {
		out.Dependents = append(out.Dependents, api.Dependent{Ticket: apiRef(d.Ticket), WaitsOn: string(d.WaitsOn)})
	}
	for _, c := range refused.Choices {
		out.Choices = append(out.Choices, string(c))
	}
	return control.WithDependents(err, out)
}

func apiMessages(msgs []state.Message) []api.Message {
	out := make([]api.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Files != nil {
			for _, ref := range m.Files.Refs {
				m.Body += "\n[slop-bot] File " + ref.RevisionID + " (binary input unsupported in CLI inbox)"
			}
		}
		out = append(out, api.Message{ID: m.ID, From: string(m.From), To: string(m.To), Kind: string(m.Kind),
			QuotesStrangers: m.QuotesStrangers, Body: m.Body, Status: string(m.Status), CreatedAt: m.CreatedAt, Links: apiLinks(m.Links)})
	}
	return out
}

func apiLinks(links []state.MessageLink) []api.MessageLink {
	var out []api.MessageLink
	for _, l := range links {
		out = append(out, api.MessageLink{Label: l.Label, URL: l.URL})
	}
	return out
}

func apiAsk(a *state.Ask) *api.Ask {
	out := &api.Ask{ID: a.ID, Agent: string(a.From), Question: a.Body, Options: a.Options, Recommend: a.Recommendation, CreatedAt: a.CreatedAt}
	if p := a.Permission; p != nil {
		out.Permission = &api.Permission{Tool: p.Tool, Input: p.Input, Cwd: p.Cwd, Reason: p.Reason}
	}
	return out
}

func apiEvent(e *state.Event) *api.Event {
	return &api.Event{Seq: e.Seq, At: e.At, Type: api.EventType(e.Type), Agent: string(e.Agent), Ticket: string(e.Ticket), Payload: e.Payload}
}

func apiLimit(l *agents.HarnessLimit) api.HarnessLimit {
	return api.HarnessLimit{Harness: l.Harness, Window: l.Window, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt,
		ReportedAt: l.ReportedAt, LapsesAt: l.LapsesAt, Threshold: l.Threshold, Held: l.Held, Weekly: l.Weekly, BackgroundHeld: l.BackgroundHeld}
}

func apiPool(u *agents.PoolUsage) api.PoolUsage {
	return api.PoolUsage{Pool: string(u.Pool), Active: u.Active, Max: u.Max}
}

// apiAgentStatus is a live agent, with what its ticket (t, nil if it
// couldn't be read) says about it, and its activity (nil before it has
// done anything).
func apiAgentStatus(a *state.Agent, t *tickets.Ticket, act *state.Activity, reviews []state.Review) api.AgentStatus {
	out := api.AgentStatus{
		ID: string(a.ID), Ticket: string(a.Ticket), State: string(a.State), Since: a.StateSince,
		Harness: a.Harness, Model: a.Model, Effort: a.Effort, Pool: string(a.Pool), Note: a.ProgressNote, Nudges: a.Nudges,
		ParkedAt: a.ParkedAt, Reviews: apiReviews(reviews),
	}
	if a.LimitWait {
		out.State = "limit_wait"
	}
	if a.NetworkRetryAt != nil {
		out.State = "network_wait"
	}
	out.NetworkSince, out.NextTryAt = a.NetworkSince, a.NetworkRetryAt
	if act != nil {
		at := act.LastEventAt
		out.LastEventAt, out.LastTool = &at, act.LastTool
	}
	if t != nil {
		out.Title, out.TicketStatus = t.Title, string(t.Status)
		for _, b := range t.BlockedBy {
			if b.Status != tickets.StatusDone {
				out.Blockers = append(out.Blockers, string(b.ID))
			}
		}
	}
	return out
}

func apiAttachment(att *agents.Attachment) *api.Attachment {
	out := &api.Attachment{
		Agent: string(att.Agent.ID), Ticket: string(att.Agent.Ticket), Title: att.Title,
		State: string(att.Agent.State), Note: att.Agent.ProgressNote, Held: apiMessages(att.Held), Released: att.Released,
		Join: att.Join,
	}
	if c := att.Command; c != nil {
		out.Command = &api.Command{Path: c.Path, Args: c.Args, Env: c.Env, Dir: c.Dir}
	}
	return out
}

func apiReasons(rs []worktree.Reason) []api.WorktreeReason {
	out := make([]api.WorktreeReason, 0, len(rs))
	for _, r := range rs {
		out = append(out, api.WorktreeReason{Kind: string(r.Kind), Detail: r.Detail})
	}
	return out
}

func apiLanded(ls []worktree.Landing) []api.WorktreeLanding {
	var out []api.WorktreeLanding
	for _, l := range ls {
		out = append(out, api.WorktreeLanding{Commit: l.Commit, Detail: l.Detail})
	}
	return out
}

func apiWorktree(e *agents.WorktreeEntry) api.Worktree {
	wt := api.Worktree{
		Ticket: string(e.Agent.Ticket), Agent: string(e.Agent.ID), AgentState: string(e.Agent.State),
		Repo: e.Worktree.Repo, Path: e.Worktree.Path, Branch: e.Worktree.Branch,
		Status: string(e.Status), Reasons: apiReasons(e.Reasons), Landed: apiLanded(e.Landed),
	}
	if e.Err != nil {
		wt.Error = e.Err.Error()
	}
	return wt
}

func apiCleaned(res *worktree.CleanupResult) api.CleanedWorktree {
	c := api.CleanedWorktree{Repo: res.Worktree.Repo, Path: res.Worktree.Path, Removed: res.Removed, Reasons: apiReasons(res.Reasons), Landed: apiLanded(res.Landed)}
	if res.Err != nil {
		c.Error = res.Err.Error()
	}
	return c
}

func apiSettings(ss []config.Setting) []api.Setting {
	out := make([]api.Setting, 0, len(ss))
	for _, s := range ss {
		out = append(out, api.Setting{Key: s.Key, Value: s.Value, Source: string(s.Source), Note: s.Note})
	}
	return out
}

func apiDefault(d *liveconfig.Default) *api.DefaultHarness {
	return &api.DefaultHarness{Name: d.Name, Source: string(d.Source), File: d.File, Ignored: d.Ignored}
}
