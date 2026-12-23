// Package githubwatch puts what other people write on GitHub in the user's
// inbox: comments on the issues tickets are shared as, and comments and
// reviews on pull requests, in the repos whose config asks for it.
//
// It only reads GitHub, by polling, and only ever tells the user. What it
// passes on may be written by anyone at all, so it goes to no agent, answers
// no question and starts nothing.
package githubwatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lowaa/go-server-kit/clock"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
)

const (
	// Every is how often each repo is read: a few calls each time, of the
	// 5000 an hour that GitHub allows.
	Every = 3 * time.Minute
	// overlap is read again each time, for what GitHub shows late.
	overlap  = 2 * time.Hour
	waitMost = time.Hour
	// maxText and maxItems bound what one note quotes.
	maxText  = 600
	maxItems = 10
)

// Store keeps how far each project was read (state.GitHubWatches).
type Store interface {
	Keep(ctx context.Context, watches []state.GitHubWatch) error
	Since(ctx context.Context, w state.GitHubWatch, now time.Time) (time.Time, error)
	Tell(ctx context.Context, project string, news []state.GitHubNews, since time.Time) ([]string, error)
}

// Shares are the tickets shared as issues (state.IssueShares).
type Shares interface {
	List(ctx context.Context) ([]*state.IssueShare, error)
}

// Projects says where a repo is on GitHub.com (githubapi.Projects).
type Projects interface {
	Of(ctx context.Context, r *config.Repo) (string, error)
}

// Options are a Watcher's inputs.
type Options struct {
	Config   interface{ Current() *config.Config }
	Store    Store
	Shares   Shares
	GitHub   githubapi.Caller
	Projects Projects
	// TellUser puts slop-bot's own note in the user's inbox.
	TellUser func(ctx context.Context, body string)
	// Told hears of each note that is in the inbox.
	Told   func(ctx context.Context, body string)
	Logger *slog.Logger
	Clock  clock.Clock
}

// Watcher reads the watched repos. Its Poll is for one caller at a time.
type Watcher struct {
	o     *Options
	login string
	// wait is how long the next poll is put off after GitHub failed.
	wait  time.Duration
	after time.Time
	// refused are the projects whose refusal the user was told of.
	refused map[string]bool
}

// New makes a Watcher.
func New(o *Options) *Watcher { return &Watcher{o: o, refused: map[string]bool{}} }

// Poll reads every watched repo once.
func (w *Watcher) Poll(ctx context.Context) error {
	watches := w.watched(ctx)
	if err := w.o.Store.Keep(ctx, watches); err != nil {
		return err
	}
	if w.o.Clock.Now().Before(w.after) {
		return nil
	}
	for _, watch := range watches {
		project := watch.Project
		if project == "" {
			continue
		}
		err := w.read(ctx, watch)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, githubapi.ErrRefused):
			w.o.Logger.Warn("github watch: a repo can't be read", "project", project, "err", err)
			if !w.refused[project] {
				w.refused[project] = true
				w.o.TellUser(ctx, fmt.Sprintf("%s can't be watched on GitHub: %v. It is tried again; watch_github in the config turns it off.", project, err))
			}
		case err != nil:
			// GitHub is away, or has had enough: the rest wait too.
			w.wait = min(max(2*w.wait, Every), waitMost)
			w.after = w.o.Clock.Now().Add(w.wait)
			return err
		default:
			delete(w.refused, project)
		}
	}
	w.wait, w.after = 0, time.Time{}
	return nil
}

// watched are the repos whose config asks for it, each project once.
func (w *Watcher) watched(ctx context.Context) []state.GitHubWatch {
	cfg := w.o.Config.Current()
	seen := map[string]bool{}
	var out []state.GitHubWatch
	for i := range cfg.Repos {
		r := &cfg.Repos[i]
		if !r.WatchGitHub {
			continue
		}
		project, err := w.o.Projects.Of(ctx, r)
		if err != nil {
			w.o.Logger.Warn("github watch: a repo isn't on GitHub", "repo", r.Name, "err", err)
			project = ""
		} else if seen[project] {
			continue
		}
		seen[project] = true
		out = append(out, state.GitHubWatch{Repo: r.Name, Project: project})
	}
	return out
}

type user struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type pull struct {
	Number int        `json:"number"`
	Title  string     `json:"title"`
	Closed *time.Time `json:"closed_at"`
	// PullRequest is nil for an issue.
	PullRequest *struct{} `json:"pull_request"`
}

// wasOpen reports whether p was open at t.
func (p *pull) wasOpen(t time.Time) bool { return p.Closed == nil || !t.After(*p.Closed) }

type written struct {
	ID        int64      `json:"id"`
	Body      string     `json:"body"`
	User      *user      `json:"user"`
	URL       string     `json:"html_url"`
	Created   time.Time  `json:"created_at"`
	Submitted *time.Time `json:"submitted_at"`
	State     string     `json:"state"`
	Issue     string     `json:"issue_url"`
	Pull      string     `json:"pull_request_url"`
	Path      string     `json:"path"`
}

// item is one thing somebody wrote.
type item struct {
	state.GitHubItem
	who, did, text, url string
}

// thread is an issue or pull request, with what is new there.
type thread struct {
	name, title string
	items       []item
}

// reading is one project being read.
type reading struct {
	w       *Watcher
	project string
	since   time.Time
	pulls   map[int]*pull
	shared  map[int]string
	threads map[int]*thread
}

func (w *Watcher) read(ctx context.Context, watch state.GitHubWatch) error {
	project := watch.Project
	now := w.o.Clock.Now()
	since, err := w.o.Store.Since(ctx, watch, now)
	if err != nil {
		return err
	}
	if w.login == "" {
		var me user
		if err := w.o.GitHub.Call(ctx, "GET", "user", nil, &me); err != nil {
			return err
		}
		w.login = me.Login
	}
	r := &reading{w: w, project: project, since: since, pulls: map[int]*pull{}, shared: map[int]string{}, threads: map[int]*thread{}}
	for _, step := range []func(context.Context) error{r.findPulls, r.findShared, r.comments, r.lineComments, r.reviews} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	// Never back: what was written before the watching began stays old.
	next := now.Add(-overlap)
	if next.Before(since) {
		next = since
	}
	told, err := w.o.Store.Tell(ctx, project, r.news(), next)
	for _, note := range told {
		w.o.Told(ctx, note)
	}
	return err
}

func (r *reading) path(rest string) string { return "repos/" + r.project + rest }

func (r *reading) sinceParam() string { return "since=" + r.since.UTC().Format(time.RFC3339) }

// findPulls finds the pull requests that something happened on, closed ones
// too: one may have been commented on and merged between two polls. GitHub
// lists them among the issues, where it can leave out the rest.
func (r *reading) findPulls(ctx context.Context) error {
	for rows, err := range githubapi.EachPage[pull](ctx, r.w.o.GitHub, r.path("/issues?state=all&"+r.sinceParam())) {
		if err != nil {
			return err
		}
		for i := range rows {
			if rows[i].PullRequest != nil {
				r.pulls[rows[i].Number] = &rows[i]
			}
		}
	}
	return nil
}

func (r *reading) findShared(ctx context.Context) error {
	shares, err := r.w.o.Shares.List(ctx)
	if err != nil {
		return err
	}
	for _, s := range shares {
		if s.Project == r.project && s.Issue != 0 {
			r.shared[s.Issue] = fmt.Sprintf("ticket %s", s.Ticket)
		}
	}
	return nil
}

func (r *reading) comments(ctx context.Context) error {
	return r.each(ctx, "/issues/comments?sort=updated&direction=asc&"+r.sinceParam(), func(c *written) {
		r.add(number(c.Issue), "comment", "commented", c.Created, c)
	})
}

func (r *reading) lineComments(ctx context.Context) error {
	return r.each(ctx, "/pulls/comments?sort=updated&direction=asc&"+r.sinceParam(), func(c *written) {
		r.add(number(c.Pull), "line", "commented on "+plain(c.Path), c.Created, c)
	})
}

var verdicts = map[string]string{
	"APPROVED": "approved it", "CHANGES_REQUESTED": "asked for changes", "COMMENTED": "reviewed it", "DISMISSED": "left a review, since dismissed",
}

func (r *reading) reviews(ctx context.Context) error {
	for _, n := range slices.Sorted(maps.Keys(r.pulls)) {
		err := r.each(ctx, "/pulls/"+strconv.Itoa(n)+"/reviews", func(c *written) {
			did, known := verdicts[c.State]
			// One without words of its own is there for its line comments.
			if !known || c.Submitted == nil || (c.State == "COMMENTED" && strings.TrimSpace(c.Body) == "") {
				return
			}
			r.add(n, "review", did, *c.Submitted, c)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *reading) each(ctx context.Context, rest string, do func(*written)) error {
	for rows, err := range githubapi.EachPage[written](ctx, r.w.o.GitHub, r.path(rest)) {
		if err != nil {
			return err
		}
		for i := range rows {
			do(&rows[i])
		}
	}
	return nil
}

// number is the one an API address ends with.
func number(address string) int {
	n, _ := strconv.Atoi(address[strings.LastIndex(address, "/")+1:])
	return n
}

// add keeps what someone else wrote on a shared issue or an open pull
// request since the last reading.
func (r *reading) add(n int, kind, did string, at time.Time, c *written) {
	if at.Before(r.since) || r.w.ours(c) {
		return
	}
	t := r.threads[n]
	if t == nil {
		t = &thread{name: fmt.Sprintf("%s#%d", r.project, n)}
		if p := r.pulls[n]; p != nil {
			t.title = plain(p.Title)
		} else if shared, ok := r.shared[n]; ok {
			t.title = shared
		} else {
			return
		}
		r.threads[n] = t
	}
	if p := r.pulls[n]; p != nil && !p.wasOpen(at) {
		return
	}
	who := "someone"
	if c.User != nil {
		who = "@" + plain(c.User.Login)
	}
	t.items = append(t.items, item{
		GitHubItem: state.GitHubItem{Key: kind + ":" + strconv.FormatInt(c.ID, 10), Written: at},
		who:        who, did: did, text: c.Body, url: r.link(c.URL),
	})
}

// ours reports whether c is by the user, as whom the agents write too, or by a
// bot.
func (w *Watcher) ours(c *written) bool {
	return c.User != nil && (strings.EqualFold(c.User.Login, w.login) || c.User.Type == "Bot" || strings.HasSuffix(c.User.Login, "[bot]"))
}

func (r *reading) link(url string) string {
	if !strings.HasPrefix(strings.ToLower(url), "https://"+githubapi.Host+"/"+r.project+"/") {
		return ""
	}
	return plain(url)
}

// news is a note for each thread.
func (r *reading) news() []state.GitHubNews {
	var out []state.GitHubNews
	for _, n := range slices.Sorted(maps.Keys(r.threads)) {
		t := r.threads[n]
		slices.SortStableFunc(t.items, func(a, b item) int { return a.Written.Compare(b.Written) })
		items := make([]state.GitHubItem, len(t.items))
		for i := range t.items {
			items[i] = t.items[i].GitHubItem
		}
		out = append(out, state.GitHubNews{Items: items, Body: t.note})
	}
	return out
}

// note is what the user reads. The words of others are quoted, so that none
// pass for slop-bot's.
func (t *thread) note(fresh []state.GitHubItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "On GitHub, %s (%s):", t.name, t.title)
	shown := 0
	for i := range t.items {
		it := &t.items[i]
		if !slices.Contains(fresh, it.GitHubItem) {
			continue
		}
		if shown++; shown > maxItems {
			continue
		}
		fmt.Fprintf(&b, "\n\n%s %s", it.who, it.did)
		if it.url != "" {
			fmt.Fprintf(&b, ": %s", it.url)
		}
		if text := excerpt(it.text); text != "" {
			b.WriteString("\n> " + strings.ReplaceAll(text, "\n", "\n> "))
		}
	}
	if shown > maxItems {
		fmt.Fprintf(&b, "\n\nand %d more there.", shown-maxItems)
	}
	return b.String()
}

func excerpt(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = plain(lines[i])
	}
	runes := []rune(strings.Join(lines, "\n"))
	if len(runes) > maxText {
		return strings.TrimSpace(string(runes[:maxText])) + "…"
	}
	return string(runes)
}

// plain is a line without what a terminal would act on, or a reader not see.
func plain(line string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case unicode.IsPrint(r):
			return r
		}
		return -1
	}, line)
}
