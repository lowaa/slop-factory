package sharing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

const (
	// SyncEvery is how often the tickets are compared with what was
	// published. GitHub is only called for what differs.
	SyncEvery = time.Minute
	retryMost = time.Hour
)

// The states of an issue, as published.
const (
	stateOpen      = "open"
	stateDone      = "completed"
	stateCancelled = "not_planned"
)

func issueState(s tickets.Status) string {
	switch s {
	case tickets.StatusDone:
		return stateDone
	case tickets.StatusCancelled:
		return stateCancelled
	}
	return stateOpen
}

// statusLine is a status in words for someone who doesn't know the tickets.
func statusLine(s tickets.Status) string {
	switch s {
	case tickets.StatusPreparing:
		return "Being looked into"
	case tickets.StatusDiscussion:
		return "Waiting on a decision"
	case tickets.StatusInProgress:
		return "Being worked on"
	case tickets.StatusDone:
		return "Done"
	case tickets.StatusCancelled:
		return "Not going ahead"
	}
	return "Ready to be worked on"
}

const (
	// commentMark is in the status comment, to find it by. It is the same
	// for every machine, so that one that takes an issue over goes on with
	// the comment there is.
	commentMark = "<!-- status-of-this-issue -->"
	unshared    = "No longer updated here"
)

func statusComment(line string) string {
	out := commentMark + "\n**Status:** " + line + "."
	if line != unshared {
		out += "\n\nThis comment is kept up to date."
	}
	return out
}

type login struct {
	Login string `json:"login"`
}

type issue struct {
	Number      int       `json:"number"`
	Repository  string    `json:"repository_url"`
	PullRequest *struct{} `json:"pull_request"`
	State       string    `json:"state"`
	Reason      string    `json:"state_reason"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	User        login     `json:"user"`
	Assignees   []login   `json:"assignees"`
}

func (i *issue) state() string {
	switch {
	case i.State == "open":
		return stateOpen
	case i.Reason == "not_planned":
		return stateCancelled
	}
	return stateDone
}

type comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	User login  `json:"user"`
}

func issues(project string) string           { return "repos/" + project + "/issues" }
func issuePath(project string, n int) string { return fmt.Sprintf("%s/%d", issues(project), n) }

func (s *Service) readIssue(ctx context.Context, project string, n int) (*issue, error) {
	var i issue
	if n < 0 {
		return nil, fmt.Errorf("%w: %d isn't an issue's number", ErrNotShareable, n)
	}
	if err := s.o.GitHub.Call(ctx, "GET", issuePath(project, n), nil, &i); err != nil {
		return nil, err
	}
	// GitHub follows a moved issue to another repo, and has pull requests
	// among the issues.
	if i.PullRequest != nil || i.Number != n || !strings.HasSuffix(strings.ToLower(i.Repository), "/repos/"+project) {
		return nil, fmt.Errorf("%w: %s#%d isn't an issue there", ErrNotShareable, project, n)
	}
	return &i, nil
}

// me is the login gh is signed in to.
func (s *Service) me(ctx context.Context) (string, error) {
	if s.login == "" {
		var l login
		if err := s.o.GitHub.Call(ctx, "GET", "user", nil, &l); err != nil {
			return "", err
		}
		s.login = l.Login
	}
	return s.login, nil
}

// retry is when a ticket whose publishing failed is tried again.
type retry struct {
	wait time.Duration
	at   time.Time
}

// Sync publishes what has changed of every ticket this machine shares.
func (s *Service) Sync(ctx context.Context) error {
	leave, err := s.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if s.o.Config.Current().Ticketing.System == config.TicketingGitHub {
		// The shared tickets are in the store that was used before: not
		// found, they would be taken for deleted. A purged one is, and no
		// later pass would come to it.
		return s.o.Store.DeletePurged(ctx)
	}
	shares, err := s.o.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, r := range shares {
		if again := s.retries[r.Ticket]; again != nil && s.o.Clock.Now().Before(again.at) {
			continue
		}
		err := s.publish(ctx, r)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, tickets.ErrUnreachable) {
			return nil // the ticket server's trouble, which it reports itself
		}
		s.settle(ctx, r, err)
		if err != nil && !errors.Is(err, githubapi.ErrRefused) {
			// GitHub is away, and would be for the rest too.
			return nil
		}
	}
	return nil
}

// settle records how publishing r went, and when to try it again.
func (s *Service) settle(ctx context.Context, r *state.IssueShare, err error) {
	if err == nil {
		delete(s.retries, r.Ticket)
		s.setProblem(ctx, r, "")
		return
	}
	s.o.Logger.Warn("sharing: publishing a ticket", "ticket", r.Ticket, "project", r.Project, "issue", r.Issue, "err", err)
	again := s.retries[r.Ticket]
	if again == nil {
		again = &retry{wait: SyncEvery}
		s.retries[r.Ticket] = again
	}
	again.at = s.o.Clock.Now().Add(again.wait)
	again.wait = min(2*again.wait, retryMost)
	if errors.Is(err, githubapi.ErrRefused) && r.Problem == "" {
		s.o.Teller.TellUser(ctx, fmt.Sprintf("ticket %s's shared issue (%s) can't be updated: %v. It is tried again; `slop-bot ticket unshare %s` stops that.",
			r.Ticket, where(r), err, r.Ticket))
	}
	s.setProblem(ctx, r, err.Error())
}

func where(r *state.IssueShare) string {
	if r.Issue == 0 {
		return "in " + r.Project
	}
	return IssueURL(r.Project, r.Issue)
}

func (s *Service) setProblem(ctx context.Context, r *state.IssueShare, problem string) {
	if r.Problem == problem {
		return
	}
	r.Problem = problem
	// A record that publish ended is gone, and must not come back.
	if kept, err := s.o.Store.Find(ctx, r.Ticket); err != nil || kept == nil {
		return
	}
	if err := s.o.Store.Put(ctx, r); err != nil {
		s.o.Logger.Warn("sharing: recording how publishing went", "ticket", r.Ticket, "err", err)
	}
}

// publish sends what differs between r's ticket and what was last
// published. Each step is recorded as it is done, so a failure leaves only
// the rest.
func (s *Service) publish(ctx context.Context, r *state.IssueShare) error {
	if r.Purged() {
		return s.end(ctx, r)
	}
	t, err := s.o.Tickets.Get(ctx, r.Ticket)
	switch {
	case errors.Is(err, tickets.ErrNotFound):
		return s.end(ctx, r)
	case err != nil:
		return err
	case t.Share.Shared() && t.Share.Machine != s.o.Machine:
		// Another machine keeps it now.
		return s.o.Store.Delete(ctx, r.Ticket)
	case t.Share.Project != r.Project || (t.Share.Issue != 0 && r.Issue != 0 && t.Share.Issue != r.Issue):
		return s.end(ctx, r)
	}
	if r.Issue == 0 {
		if err := s.make(ctx, r); err != nil {
			return err
		}
	}
	if t, err = s.linkMade(ctx, r, t); err != nil {
		return err
	}
	if err := s.patch(ctx, r, t); err != nil {
		return err
	}
	if err := s.note(ctx, r, statusLine(t.Status)); err != nil {
		return err
	}
	return s.watchAssignees(ctx, r, t)
}

// linkMade puts r's issue on its ticket t, if it isn't there yet.
func (s *Service) linkMade(ctx context.Context, r *state.IssueShare, t *tickets.Ticket) (*tickets.Ticket, error) {
	if t.Share.Issue != 0 {
		return t, nil
	}
	made := t.Share
	made.Issue = r.Issue
	t, err := s.link(ctx, r.Ticket, t.Share, made)
	if err != nil {
		return nil, err
	}
	s.o.Teller.NoticeShared(ctx, t)
	return t, nil
}

// make makes the issue with the approved text, unless an earlier try whose
// answer was lost did.
func (s *Service) make(ctx context.Context, r *state.IssueShare) error {
	if r.Tried {
		if err := s.find(ctx, r); err != nil || r.Issue != 0 {
			return err
		}
	}
	r.Tried = true
	if err := s.o.Store.Put(ctx, r); err != nil {
		return err
	}
	var made issue
	if err := s.o.GitHub.Call(ctx, "POST", issues(r.Project), map[string]string{"title": r.Title, "body": r.Body}, &made); err != nil {
		return err
	}
	if made.Number <= 0 {
		return fmt.Errorf("github: making an issue in %s: the answer has no number", r.Project)
	}
	return s.made(ctx, r, made.Number)
}

func (s *Service) made(ctx context.Context, r *state.IssueShare, n int) error {
	r.Issue, r.IssueState = n, stateOpen
	return s.o.Store.Put(context.WithoutCancel(ctx), r)
}

// clockSkew allows for GitHub's clock being behind this machine's.
const clockSkew = 10 * time.Minute

// find looks for the issue that r's mark is in. Only this login's count, as
// anyone may copy the mark.
func (s *Service) find(ctx context.Context, r *state.IssueShare) error {
	me, err := s.me(ctx)
	if err != nil {
		return err
	}
	since := r.CreatedAt.Add(-clockSkew).UTC().Format(time.RFC3339)
	path := issues(r.Project) + "?state=all&sort=created&direction=desc&since=" + url.QueryEscape(since)
	for rows, err := range githubapi.EachPage[issue](ctx, s.o.GitHub, path) {
		if err != nil {
			return err
		}
		for i := range rows {
			if rows[i].PullRequest == nil && rows[i].User.Login == me && strings.Contains(rows[i].Body, markLine(r.Mark)) {
				return s.made(ctx, r, rows[i].Number)
			}
		}
	}
	return nil
}

// patch brings the issue's title and state up to date. What someone changed
// on GitHub is left, until the ticket itself changes.
func (s *Service) patch(ctx context.Context, r *state.IssueShare, t *tickets.Ticket) error {
	fields := map[string]string{}
	next := *r
	if t.Title != r.Title && t.Title != r.Withheld {
		ok, err := s.mayRetitle(ctx, r, t)
		if err != nil {
			return err
		}
		if ok {
			fields["title"], next.Title = t.Title, t.Title
		}
	}
	if t.Title == r.Title || fields["title"] != "" {
		next.Withheld = ""
	} else {
		next.Withheld = t.Title
	}
	if want := issueState(t.Status); want != r.IssueState {
		next.IssueState = want
		fields["state"], fields["state_reason"] = "closed", want
		if want == stateOpen {
			fields["state"], fields["state_reason"] = "open", "reopened"
		}
	}
	if len(fields) > 0 {
		if err := s.o.GitHub.Call(ctx, "PATCH", issuePath(r.Project, r.Issue), fields, nil); err != nil {
			return err
		}
	}
	if next == *r {
		return nil
	}
	*r = next
	return s.o.Store.Put(context.WithoutCancel(ctx), r)
}

// mayRetitle reports whether the ticket's new title may be published. Nobody
// approved it, and an agent may have written it, so one that says something
// private is kept back, and the user told once.
func (s *Service) mayRetitle(ctx context.Context, r *state.IssueShare, t *tickets.Ticket) (bool, error) {
	n, err := s.names(ctx, r.Project, t)
	if err != nil {
		return false, err
	}
	private := n.check(t.Title)
	if private == nil {
		return true, nil
	}
	s.o.Teller.TellUser(ctx, fmt.Sprintf("ticket %s's new title isn't on its shared issue (%s): %v", t.ID, where(r), private))
	return false, nil
}

// note has the status comment say line.
func (s *Service) note(ctx context.Context, r *state.IssueShare, line string) error {
	if r.Note == line {
		return nil
	}
	body := map[string]string{"body": statusComment(line)}
	if r.CommentID == 0 {
		if err := s.findComment(ctx, r); err != nil {
			return err
		}
	}
	if r.CommentID != 0 {
		err := s.o.GitHub.Call(ctx, "PATCH", fmt.Sprintf("%s/comments/%d", issues(r.Project), r.CommentID), body, nil)
		if err == nil {
			r.Note = line
			return s.o.Store.Put(context.WithoutCancel(ctx), r)
		}
		if !errors.Is(err, githubapi.ErrNotFound) {
			return err
		}
		// Someone deleted it: post another.
	}
	var posted comment
	if err := s.o.GitHub.Call(ctx, "POST", issuePath(r.Project, r.Issue)+"/comments", body, &posted); err != nil {
		return err
	}
	r.CommentID, r.Note = posted.ID, line
	return s.o.Store.Put(context.WithoutCancel(ctx), r)
}

// findComment looks for a status comment that is there already: this
// machine's, when the answer to posting it was lost, or that of the machine
// that kept the issue before.
func (s *Service) findComment(ctx context.Context, r *state.IssueShare) error {
	me, err := s.me(ctx)
	if err != nil {
		return err
	}
	for rows, err := range githubapi.EachPage[comment](ctx, s.o.GitHub, issuePath(r.Project, r.Issue)+"/comments") {
		if err != nil {
			return err
		}
		for _, c := range rows {
			if c.User.Login == me && strings.HasPrefix(c.Body, commentMark) {
				r.CommentID = c.ID
				return nil
			}
		}
	}
	return nil
}

// end says on the issue that it is no longer updated, and forgets it. An
// issue that is gone has nobody to tell.
func (s *Service) end(ctx context.Context, r *state.IssueShare) error {
	if r.Issue == 0 && r.Tried {
		if err := s.find(ctx, r); err != nil && !errors.Is(err, githubapi.ErrRefused) {
			return err
		}
	}
	if r.Issue != 0 {
		if err := s.note(ctx, r, unshared); err != nil && !errors.Is(err, githubapi.ErrRefused) {
			return err
		}
	}
	return s.o.Store.Delete(ctx, r.Ticket)
}
