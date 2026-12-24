package github

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/local"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func (s *System) Start(ctx context.Context, after tickets.Cursor) error {
	s.life.Lock()
	defer s.life.Unlock()
	if err := s.Projection.Start(ctx, after); err != nil {
		return err
	}
	run, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go s.follow(run)
	return nil
}

func (s *System) follow(ctx context.Context) {
	defer close(s.done)
	for {
		s.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.clock.After(time.Minute):
		}
	}
}

func (s *System) Stop(ctx context.Context) error {
	s.life.Lock()
	defer s.life.Unlock()
	if s.cancel != nil {
		s.cancel()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
		}
	}
	return s.Projection.Stop(ctx)
}

func (s *System) Close() error {
	return errors.Join(s.Stop(context.Background()), s.Projection.Close())
}

func (s *System) Health() tickets.FeedHealth {
	if h := s.Projection.Health(); !h.Healthy() {
		return h
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	return s.health
}

// SyncNow runs one issue/comment poll immediately, without waiting for the
// minute timer; it is safe to call alongside the timer because scans lock per
// project.
func (s *System) SyncNow(ctx context.Context) {
	s.poll(ctx)
}

// SyncProject is SyncNow for the one repo whose project ("owner/name") is
// given, for a webhook delivery about it. Another project's is ignored.
func (s *System) SyncProject(ctx context.Context, project string) {
	for _, r := range s.repos {
		if !strings.EqualFold(r.project, project) {
			continue
		}
		// Health stays the timer's to report: it covers every repo.
		if err := s.scan(ctx, r); err != nil && ctx.Err() == nil {
			s.log.Warn("github: polling issues", "repo", r.name, "err", err)
		}
	}
}

// Posted reports whether slop-bot itself posted the issue comment with
// GitHub's id commentID on ticket id, for an agent or for the user.
func (s *System) Posted(ctx context.Context, id ident.TicketID, commentID string) (bool, error) {
	authors, err := s.CommentAuthors(ctx, id)
	_, ours := authors["github:"+commentID]
	return ours, err
}

func (s *System) poll(ctx context.Context) {
	// A large history or a slow endpoint must not starve all other repos.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	results := make(chan error, len(s.repos))
	for _, r := range s.repos {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := s.scan(ctx, r); err != nil {
				s.log.Warn("github: polling issues", "repo", r.name, "err", err)
				results <- fmt.Errorf("%s: %w", r.name, err)
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	close(results)
	var failed []error
	for err := range results {
		failed = append(failed, err)
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if len(failed) == 0 {
		s.health = tickets.FeedHealth{}
		return
	}
	if s.health.Err == nil {
		s.health.Since = s.clock.Now()
	}
	s.health.Err = errors.Join(failed...)
}

// Serialize a project's page reads with its mutations. Otherwise an old
// page arriving after a successful PATCH could undo a local transition.
func (s *System) scan(ctx context.Context, r *repo) error {
	unlock, err := s.locks.Lock(ctx, ident.TicketID(r.name))
	if err != nil {
		return err
	}
	defer unlock()
	high := r.since
	var first error
	for rows, err := range githubapi.EachPage[issue](ctx, s.api, r.query()) {
		if err != nil {
			return err
		}
		for i := range rows {
			item := &rows[i]
			if err := s.scanIssue(ctx, r, item); err != nil && first == nil {
				first = err
			}
			// GitHub's timestamps have second resolution. Re-read the boundary.
			if since := item.Updated.Add(-time.Second); since.After(high) {
				high = since
			}
		}
	}
	if first != nil {
		return first
	}
	if high.After(r.since) {
		if err := s.SaveCheckpoint(ctx, r.project, high); err != nil {
			return err
		}
		r.since = high
	}
	return nil
}

func (s *System) scanIssue(ctx context.Context, r *repo, item *issue) error {
	if item.PullRequest != nil {
		return nil
	}
	if err := s.absorb(ctx, r, item); err != nil {
		return err
	}
	if item.Dependencies == nil || item.State == "closed" {
		return nil
	}
	t, err := s.Projection.Get(ctx, r.id(item.Number))
	if err != nil {
		return err
	}
	return s.syncDependencies(ctx, &current{repo: r, issue: item, ticket: t, path: r.path(item.Number)})
}

func (s *System) absorb(ctx context.Context, r *repo, i *issue) error {
	return s.record(ctx, r, i, true)
}

// Only a read under this project's lock may change an existing ticket.
// An issue embedded in another project's dependencies may have gone stale.
func (s *System) record(ctx context.Context, r *repo, i *issue, authoritative bool) error {
	if err := i.check(r, i.Number); err != nil {
		return err
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	id := r.id(i.Number)
	key := strconv.FormatInt(i.ID, 10)
	if link, ok := s.Link(id); ok {
		if link.RemoteKey != key || link.Source != r.project {
			return fmt.Errorf("github: identity of %s changed", id)
		}
	} else {
		nt := &tickets.NewTicket{Title: i.Title, Body: i.Body, Repos: []string{r.name}, Assignee: i.assignee()}
		_, err := s.Import(ctx, ident.UserPrincipal(), nt, i.link(r))
		return err
	}
	if !authoritative {
		return nil
	}
	snap := &local.Snapshot{ID: id, Title: i.Title, Body: i.Body, Assignee: i.assignee(), Closed: i.closed()}
	wf, wfErr := s.Projection.GetWorkflow(ctx, id)
	if wfErr != nil && !errors.Is(wfErr, tickets.ErrNotFound) {
		return wfErr
	}
	if wfErr == nil && wf != nil {
		closed, override, err := s.workflowIssueChange(ctx, r, i, id, wf)
		if err != nil {
			return err
		}
		if override {
			snap.Closed = closed
		}
	}
	return s.Reconcile(ctx, snap)
}

func (i *issue) link(r *repo) local.Link {
	return local.Link{CreatedAt: i.Created, UpdatedAt: i.Updated, Closed: i.closed(), ExternalID: r.id(i.Number), Source: r.project, RemoteKey: strconv.FormatInt(i.ID, 10)}
}

type current struct {
	repo          *repo
	issue         *issue
	ticket        *tickets.Ticket
	path          string
	unlock        func()
	remoteBlocked bool
}

// lock reads the actual issue before granting authority or writing. A
// cached assignment alone never starts an agent or permits a merge.
func (s *System) lock(ctx context.Context, id ident.TicketID) (*current, error) {
	r, n, err := s.route(id)
	if err != nil {
		return nil, err
	}
	unlock, err := s.locks.Lock(ctx, ident.TicketID(r.name))
	if err != nil {
		return nil, err
	}
	c := &current{repo: r, path: r.path(n), unlock: unlock, issue: &issue{}}
	if err = s.refresh(ctx, c, n); err != nil {
		unlock()
		return nil, err
	}
	return c, nil
}

func (s *System) refresh(ctx context.Context, c *current, n int) error {
	if err := s.api.Call(ctx, "GET", c.path, nil, c.issue); err != nil {
		return err
	}
	if err := c.issue.check(c.repo, n); err != nil {
		return err
	}
	if err := s.absorb(ctx, c.repo, c.issue); err != nil {
		return err
	}
	var err error
	c.ticket, err = s.Projection.Get(ctx, c.repo.id(n))
	return err
}

func (s *System) Snapshot(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if _, _, err := s.route(id); err != nil {
		return nil, err
	}
	return s.Projection.Get(ctx, id)
}

func (s *System) Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	c, err := s.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer c.unlock()
	if err := s.syncDependencies(ctx, c); err != nil {
		return nil, err
	}
	if err := s.comments(ctx, c); err != nil {
		return nil, err
	}
	return c.ticket, nil
}

func (s *System) List(ctx context.Context, q *tickets.Query) (*tickets.TicketPage, error) {
	page, err := s.Projection.List(ctx, q)
	if err != nil || q == nil || !q.WithComments {
		return page, err
	}
	for j, t := range page.Tickets {
		if page.Tickets[j], err = s.Get(ctx, t.ID); err != nil {
			return nil, err
		}
	}
	return page, nil
}

func (s *System) Claim(ctx context.Context, by ident.Principal, id ident.TicketID, machine *tickets.Machine) (*tickets.Ticket, error) {
	c, err := s.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	defer c.unlock()
	if c.ticket.AssigneeID != s.user || c.ticket.Status.Terminal() {
		return nil, fmt.Errorf("%w: %s is not open and assigned solely to %s", tickets.ErrClaimed, id, s.user)
	}
	if err := s.dependencies(ctx, c); err != nil {
		return nil, err
	}
	if c.ticket.Status == tickets.StatusOpen && (c.remoteBlocked || len(c.ticket.BlockedBy) != 0) {
		return nil, tickets.ErrBlocked
	}
	if err := s.comments(ctx, c); err != nil {
		return nil, err
	}
	t, err := s.Projection.Claim(ctx, by, id, machine)
	if err != nil {
		return nil, err
	}
	t.Comments = c.ticket.Comments
	return t, nil
}

// workflowIssueChange turns a GitHub issue's close or reopen into the user's
// chart event, and reports whether a terminal stage pins the local status.
func (s *System) workflowIssueChange(ctx context.Context, r *repo, i *issue, id ident.TicketID, wf *tickets.Workflow) (tickets.Status, bool, error) {
	terminal := wf.Stage == tickets.StageDone || wf.Stage == tickets.StageCancelled
	closed := i.closed()
	if (closed == tickets.StatusDone || closed == tickets.StatusCancelled) && !terminal {
		if err := s.markIssueTerminal(ctx, r, i, id, closed); err != nil {
			return "", false, err
		}
	} else if i.State == "open" && terminal && i.Updated.After(wf.UpdatedAt) {
		if err := s.reopenUnlessPending(ctx, id); err != nil {
			return "", false, err
		}
	}
	cur, err := s.Projection.GetWorkflow(ctx, id)
	if err != nil {
		if errors.Is(err, tickets.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	switch cur.Stage {
	case tickets.StageDone:
		return tickets.StatusDone, true, nil
	case tickets.StageCancelled:
		return tickets.StatusCancelled, true, nil
	}
	return "", false, nil
}

func (s *System) reopenUnlessPending(ctx context.Context, id ident.TicketID) error {
	if s.pending != nil {
		pending, err := s.pending(ctx, id)
		if err != nil {
			return err
		}
		if pending {
			return nil
		}
	}
	return s.reopenIssue(ctx, id)
}

func (s *System) markIssueDone(ctx context.Context, r *repo, i *issue, id ident.TicketID) error {
	return s.markIssueTerminal(ctx, r, i, id, tickets.StatusDone)
}

func (s *System) markIssueTerminal(ctx context.Context, r *repo, i *issue, id ident.TicketID, closed tickets.Status) error {
	ev := tickets.WorkflowEvent(tickets.WorkflowMarkDone{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}})
	if closed == tickets.StatusCancelled {
		// It is closed already, so nobody is left to ask: what waits on it
		// stays blocked, and the user is shown it.
		ev = tickets.WorkflowCancel{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}},
			Dependents: &tickets.DependentsDecision{Choice: tickets.DependentsKeepBlocked}}
	}
	_, err := s.Projection.ChangeWorkflow(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{Event: ev})
	if !errors.Is(err, tickets.ErrWorkflowRefused) {
		return err
	}
	// The chart refused (an epic with open children): put the issue back.
	var updated issue
	if pErr := s.api.Call(ctx, "PATCH", r.path(i.Number), map[string]any{"state": "open", "state_reason": "reopened"}, &updated); pErr != nil {
		return pErr
	}
	if err := updated.check(r, i.Number); err != nil {
		return err
	}
	*i = updated
	return nil
}

func (s *System) reopenIssue(ctx context.Context, id ident.TicketID) error {
	_, err := s.Projection.ChangeWorkflow(ctx, ident.UserPrincipal(), id, &tickets.WorkflowChange{
		Event: tickets.WorkflowReopen{WorkflowEventBase: tickets.WorkflowEventBase{Who: tickets.Actor{Kind: tickets.ActorUser}}},
	})
	if errors.Is(err, tickets.ErrWorkflowRefused) {
		return nil
	}
	return err
}
