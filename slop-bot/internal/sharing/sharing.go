// Package sharing publishes single tickets as GitHub issues, for people who
// can't see the tickets, and keeps each issue's title, state and one status
// comment up to date.
//
// It goes one way: nothing on GitHub changes a ticket. Only the user shares,
// having approved the exact text (Preview), and only that text is sent. The
// link is on the ticket (tickets.Share), reserved before GitHub is called, so
// that of several machines one makes the issue. What was last published is
// this machine's own record (state.IssueShare), compared with the ticket to
// see whether anything is to be sent; a failure is tried again.
package sharing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/ticketing/api"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

var (
	// ErrPrivate is a text that says something private (PrivateError).
	ErrPrivate = errors.New("the text can't be published")
	// ErrPrivateRepo refuses a private repo that the user didn't say to use.
	ErrPrivateRepo = errors.New("the ticket's repo is private: say so (--private-repo) to share the ticket with the people who can read it")
	// ErrShared is a ticket that is shared already.
	ErrShared = errors.New("the ticket is shared already")
	// ErrIsIssue is a ticket of the GitHub ticketing system.
	ErrIsIssue = errors.New("the ticket is a GitHub issue already (ticketing.system is github)")
	// ErrChanged is an approval of a text that isn't what would be published
	// now.
	ErrChanged = errors.New("what would be published has changed since it was shown: look at it again")
	// ErrNotShareable is a ticket or issue that can't be shared as asked.
	ErrNotShareable = errors.New("the ticket can't be shared")
	// ErrServerOld is a slop-tickets server from before there was sharing.
	ErrServerOld = errors.New("the slop-tickets server is too old to share tickets: upgrade it first. Nothing was published")
)

// Store keeps what was published (state.IssueShares).
type Store interface {
	Put(ctx context.Context, s *state.IssueShare) error
	Find(ctx context.Context, ticket ident.TicketID) (*state.IssueShare, error)
	List(ctx context.Context) ([]*state.IssueShare, error)
	Delete(ctx context.Context, ticket ident.TicketID) error
	// DeletePurged deletes those of tickets that retention purged.
	DeletePurged(ctx context.Context) error
}

// Tickets is what sharing uses of the ticketing system.
type Tickets interface {
	Get(ctx context.Context, id ident.TicketID) (*tickets.Ticket, error)
	Update(ctx context.Context, by ident.Principal, id ident.TicketID, ch *tickets.TicketChange) (*tickets.Ticket, error)
}

// Projects says where a repo is on GitHub.com (githubapi.Projects).
type Projects interface {
	Of(ctx context.Context, r *config.Repo) (string, error)
}

// Teller tells the people and agents concerned (agents.Manager).
type Teller interface {
	TellUser(ctx context.Context, body string)
	NoticeShared(ctx context.Context, t *tickets.Ticket)
}

// Options are a Service's inputs.
type Options struct {
	Tickets  Tickets
	Store    Store
	Config   interface{ Current() *config.Config }
	GitHub   githubapi.Caller
	Projects Projects
	Teller   Teller
	Machine  ident.MachineID
	// Home is the user's home directory, which no published text may name.
	Home   string
	Logger *slog.Logger
	Clock  clock.Clock
	// AttemptFor is DefaultAttemptFor when zero.
	AttemptFor time.Duration
}

// DefaultAttemptFor bounds a preview, and sharing with its first try at
// publishing, which the user waits for. The browser's API gives an answer 15
// seconds in all.
const DefaultAttemptFor = 8 * time.Second

// Service shares tickets.
type Service struct {
	o       *Options
	visible *visibility
	// gate is held for each share and each pass, so that no two publish one
	// ticket at once. A channel, for a wait that can be given up.
	gate chan struct{}
	// The rest is guarded by gate.
	login   string
	retries map[ident.TicketID]*retry
	// looked is when each ticket's issue was last read for its assignees.
	looked map[ident.TicketID]time.Time
}

// New makes a Service.
func New(o *Options) *Service {
	opts := *o
	if opts.AttemptFor == 0 {
		opts.AttemptFor = DefaultAttemptFor
	}
	s := &Service{o: &opts, gate: make(chan struct{}, 1), retries: map[ident.TicketID]*retry{}, looked: map[ident.TicketID]time.Time{}}
	s.visible = &visibility{s: s, seen: map[string]seen{}}
	return s
}

func (s *Service) enter(ctx context.Context) (leave func(), err error) {
	select {
	case s.gate <- struct{}{}:
		return func() { <-s.gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Request is what the user asks to share.
type Request struct {
	// Issue is one that is there already, to be used instead of a new one.
	Issue int
	// PrivateRepo says that the repo may be private.
	PrivateRepo bool
	// Approval is the Preview's, for Share.
	Approval string
}

// Preview is what sharing would publish, exactly.
type Preview struct {
	Project string
	Private bool
	// Issue is the one to be used, 0 for a new one; IssueTitle is its own.
	Issue      int
	IssueTitle string
	// Title and Body are a new issue's.
	Title, Body string
	// Comment is the status comment.
	Comment string
	// Notes are what else will happen on GitHub.
	Notes []string
	// Approval names all of the above, for Share.
	Approval string

	ticket *tickets.Ticket
	mark   string
	state  string
}

// Preview is what sharing ticket id would publish, or why it is refused.
func (s *Service) Preview(ctx context.Context, by ident.Principal, id ident.TicketID, req *Request) (*Preview, error) {
	ctx, cancel := context.WithTimeout(ctx, s.o.AttemptFor)
	defer cancel()
	if !by.IsUser() {
		return nil, tickets.ErrShareUserOnly
	}
	if s.o.Config.Current().Ticketing.System == config.TicketingGitHub {
		return nil, ErrIsIssue
	}
	t, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	p := &Preview{ticket: t, Issue: req.Issue, Comment: statusComment(statusLine(t.Status))}
	if p.Project, err = s.project(ctx, t); err != nil {
		return nil, err
	}
	if err := s.unlinked(ctx, p); err != nil {
		return nil, err
	}
	if err := s.repo(ctx, p, req.PrivateRepo); err != nil {
		return nil, err
	}
	if req.Issue != 0 {
		err = s.adopting(ctx, p)
	} else {
		err = s.creating(ctx, p)
	}
	if err != nil {
		return nil, err
	}
	p.Approval = digest(p.Project, p.Issue, p.IssueTitle, p.Title, p.Body, p.Comment, p.Notes, p.state)
	return p, nil
}

// project is that of the ticket's primary repo.
func (s *Service) project(ctx context.Context, t *tickets.Ticket) (string, error) {
	if len(t.Repos) == 0 {
		return "", fmt.Errorf("%w: it names no repo to make the issue in", ErrNotShareable)
	}
	r, ok := s.o.Config.Current().Repo(t.Repos[0])
	if !ok {
		return "", fmt.Errorf("%w here: this machine has no repo %q", ErrNotShareable, t.Repos[0])
	}
	project, err := s.o.Projects.Of(ctx, r)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotShareable, err)
	}
	return project, nil
}

// unlinked refuses a ticket that is shared, but for two cases: a link this
// machine reserved and then did nothing with, and naming the linked issue
// again, which moves its upkeep to this machine.
func (s *Service) unlinked(ctx context.Context, p *Preview) error {
	has := p.ticket.Share
	if !has.Shared() {
		return nil
	}
	mine, err := s.o.Store.Find(ctx, p.ticket.ID)
	if err != nil {
		return err
	}
	unused := has.Machine == s.o.Machine && has.Issue == 0
	again := has.Issue != 0 && has.Issue == p.Issue && has.Project == p.Project
	if mine == nil && (unused || again) {
		return nil
	}
	if has.Issue == 0 {
		return fmt.Errorf("%w: its issue in %s is still to be made", ErrShared, has.Project)
	}
	return fmt.Errorf("%w, as %s", ErrShared, IssueURL(has.Project, has.Issue))
}

func (s *Service) repo(ctx context.Context, p *Preview, privateToo bool) error {
	var r repository
	if err := s.o.GitHub.Call(ctx, "GET", "repos/"+p.Project, nil, &r); err != nil {
		return err
	}
	p.Private = r.Private
	switch {
	case r.Private && !privateToo:
		return fmt.Errorf("%s: %w", p.Project, ErrPrivateRepo)
	case r.Archived:
		return fmt.Errorf("%w: %s is archived", ErrNotShareable, p.Project)
	case !r.Issues:
		return fmt.Errorf("%w: %s has its issues turned off", ErrNotShareable, p.Project)
	}
	return nil
}

func (s *Service) adopting(ctx context.Context, p *Preview) error {
	i, err := s.readIssue(ctx, p.Project, p.Issue)
	if err != nil {
		return err
	}
	p.IssueTitle, p.state = i.Title, i.state()
	p.Notes = append(p.Notes, "The issue's title and description stay as they are. If the ticket's title changes later, the issue takes it.")
	switch want := issueState(p.ticket.Status); {
	case want == p.state:
	case want == stateOpen:
		p.Notes = append(p.Notes, "The issue is reopened, as the ticket is "+string(p.ticket.Status)+".")
	default:
		p.Notes = append(p.Notes, "The issue is closed, as the ticket is "+string(p.ticket.Status)+".")
	}
	return nil
}

// GitHub's own limits.
const (
	maxTitle = 256
	maxBody  = 65536
)

var mention = regexp.MustCompile("(?:^|[^A-Za-z0-9_`/])(@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:/[A-Za-z0-9._-]+)?)")

func (s *Service) creating(ctx context.Context, p *Preview) error {
	t := p.ticket
	// The same for as long as the ticket is as it was shown, and nothing
	// that could be told from it.
	p.mark = digest(string(s.o.Machine), string(t.ID), t.Version)[:24]
	p.Title, p.Body = t.Title, markLine(p.mark)
	if body := strings.TrimSpace(t.Body); body != "" {
		p.Body = body + "\n\n" + p.Body
	}
	if utf8.RuneCountInString(p.Title) > maxTitle || utf8.RuneCountInString(p.Body) > maxBody {
		return fmt.Errorf("%w: GitHub takes a title of %d characters and a description of %d", ErrNotShareable, maxTitle, maxBody)
	}
	n, err := s.names(ctx, p.Project, t)
	if err != nil {
		return err
	}
	if err := n.check(p.Title, p.Body); err != nil {
		return err
	}
	var who []string
	for _, m := range mention.FindAllStringSubmatch(p.Title+"\n"+p.Body, -1) {
		if !slices.Contains(who, m[1]) {
			who = append(who, m[1])
		}
	}
	if len(who) > 0 {
		p.Notes = append(p.Notes, "GitHub notifies the people it names: "+strings.Join(who, ", ")+".")
	}
	if odd := unseen(p.Title + p.Body); odd != "" {
		p.Notes = append(p.Notes, "The text has characters that don't show: "+odd+".")
	}
	if t.Status.Terminal() {
		p.Notes = append(p.Notes, "The issue is closed at once, as the ticket is "+string(t.Status)+".")
	}
	return nil
}

// unseen lists the characters of text that a reader wouldn't see, and so
// wouldn't know they approve.
func unseen(text string) string {
	var odd []string
	for _, r := range text {
		if unicode.IsPrint(r) || r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if code := fmt.Sprintf("%U", r); !slices.Contains(odd, code) {
			odd = append(odd, code)
		}
	}
	return strings.Join(odd, ", ")
}

func markLine(mark string) string { return "<!-- " + mark + " -->" }

func digest(parts ...any) string {
	// Strings, numbers and lists of them always encode.
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Result is a ticket just shared.
type Result struct {
	Share tickets.Share
	// Pending is why GitHub hasn't everything yet; it is tried again. Blank
	// when it has.
	Pending string
}

// Share publishes what req.Approval approves, and links the ticket to it. If
// GitHub can't be reached the ticket is shared all the same, and its issue
// follows.
func (s *Service) Share(ctx context.Context, by ident.Principal, id ident.TicketID, req *Request) (*Result, error) {
	leave, err := s.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	// One budget for all that GitHub is asked. Past the preview the caller
	// going away must not leave it half done.
	attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.o.AttemptFor)
	defer cancel()
	p, err := s.Preview(attempt, by, id, req)
	if err != nil {
		return nil, err
	}
	if req.Approval != p.Approval {
		return nil, ErrChanged
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.endEarlier(attempt, id, p); err != nil {
		return nil, err
	}
	link := tickets.Share{Project: p.Project, Issue: p.Issue, Machine: s.o.Machine}
	t, err := s.link(ctx, id, p.ticket.Share, link)
	if err != nil {
		return nil, err
	}
	r := &state.IssueShare{Ticket: id, Project: p.Project, Issue: p.Issue, Mark: p.mark, Title: t.Title, Body: p.Body, IssueState: p.state}
	if p.Issue == 0 {
		r.Title = p.Title
	}
	if err := s.o.Store.Put(ctx, r); err != nil {
		_, undo := s.link(ctx, id, link, p.ticket.Share)
		return nil, errors.Join(err, undo)
	}
	delete(s.retries, id)
	if p.Issue != 0 {
		s.o.Teller.NoticeShared(ctx, t)
	}
	return s.settleFirst(ctx, r, link, s.publish(attempt, r))
}

// endEarlier closes off an issue the ticket was shared as before, which Sync
// hasn't come to yet: the new record takes the place of that one's.
func (s *Service) endEarlier(ctx context.Context, id ident.TicketID, p *Preview) error {
	was, err := s.o.Store.Find(ctx, id)
	if err != nil || was == nil || (was.Project == p.Project && was.Issue != 0 && was.Issue == p.Issue) {
		return err
	}
	if err := s.end(ctx, was); err != nil {
		return fmt.Errorf("the issue it was shared as before can't be told yet that it isn't updated any more, try again in a minute: %w", err)
	}
	return nil
}

// settleFirst is settle for the try that the user waited for.
func (s *Service) settleFirst(ctx context.Context, r *state.IssueShare, link tickets.Share, err error) (*Result, error) {
	if err != nil && r.Issue == 0 && errors.Is(err, githubapi.ErrRefused) {
		// It would be refused again: better said now than tried for ever.
		_, undo := s.link(ctx, r.Ticket, link, tickets.Share{})
		return nil, errors.Join(err, undo, s.o.Store.Delete(ctx, r.Ticket))
	}
	s.settle(ctx, r, err)
	out := &Result{Share: tickets.Share{Project: r.Project, Issue: r.Issue, Machine: s.o.Machine}}
	if err != nil {
		out.Pending = err.Error()
	}
	return out, nil
}

// link moves the ticket's link from was to is.
func (s *Service) link(ctx context.Context, id ident.TicketID, was, is tickets.Share) (*tickets.Ticket, error) {
	t, err := s.o.Tickets.Update(ctx, ident.UserPrincipal(), id, &tickets.TicketChange{IfShare: &was, Share: &is})
	if errors.Is(err, api.ErrUnsupported) {
		return nil, fmt.Errorf("%w (%w)", ErrServerOld, err)
	}
	return t, err
}

// Unshare unlinks ticket id. Its issue stays, and is told that it is no
// longer updated by the machine that kept it.
func (s *Service) Unshare(ctx context.Context, by ident.Principal, id ident.TicketID) (tickets.Share, error) {
	if !by.IsUser() {
		return tickets.Share{}, tickets.ErrShareUserOnly
	}
	t, err := s.o.Tickets.Get(ctx, id)
	if err != nil {
		return tickets.Share{}, err
	}
	if t.Share.Shared() {
		_, err = s.link(ctx, id, t.Share, tickets.Share{})
	}
	return t.Share, err
}

// Problem is why t's issue isn't up to date; blank when it is, or when
// another machine keeps it.
func (s *Service) Problem(ctx context.Context, t *tickets.Ticket) string {
	if t.Share.Machine != s.o.Machine {
		return ""
	}
	r, err := s.o.Store.Find(ctx, t.ID)
	switch {
	case err != nil:
		return err.Error()
	case r == nil:
		// The daemon stopped between linking the ticket and recording it.
		return "sharing it was cut short: share it again"
	case r.Problem == "" && r.Withheld != "":
		return "the ticket's new title names something private, so the issue keeps its old one"
	}
	return r.Problem
}

// IssueURL is an issue's page.
func IssueURL(project string, issue int) string {
	return fmt.Sprintf("https://%s/%s/issues/%d", githubapi.Host, project, issue)
}
