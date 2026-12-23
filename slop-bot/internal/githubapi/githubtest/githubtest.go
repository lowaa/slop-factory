// Package githubtest is a small GitHub in memory, behind the gh command, for
// tests of what is published there.
package githubtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
)

// User is who gh is signed in as.
const User = "octo-owner"

// Account is a GitHub login.
type Account struct {
	Login string `json:"login"`
}

// Repo is a repo's settings.
type Repo struct {
	Private  bool `json:"private"`
	Issues   bool `json:"has_issues"`
	Archived bool `json:"archived"`
}

// Issue is an issue, or a pull request when PullRequest is set.
type Issue struct {
	Number      int        `json:"number"`
	Repository  string     `json:"repository_url"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	State       string     `json:"state"`
	Reason      string     `json:"state_reason"`
	User        Account    `json:"user"`
	Assignees   []Account  `json:"assignees"`
	Created     time.Time  `json:"created_at"`
	PullRequest *struct{}  `json:"pull_request,omitempty"`
	Comments    []*Comment `json:"-"`
}

// Comment is a comment on an issue.
type Comment struct {
	ID   int64   `json:"id"`
	Body string  `json:"body"`
	User Account `json:"user"`
}

// GitHub is an execx.Runner that answers `gh api`.
type GitHub struct {
	Now func() time.Time

	mu     sync.Mutex
	repos  map[string]*Repo
	issues map[string][]*Issue
	nextID int64
	calls  []string
	// fail is what the next calls whose "METHOD path" has the key's prefix
	// answer with.
	fail map[string]*failure
}

type failure struct {
	stderr string
	after  bool
}

// New is a GitHub with public repos of these names (owner/name).
func New(now func() time.Time, public ...string) *GitHub {
	g := &GitHub{Now: now, repos: map[string]*Repo{}, issues: map[string][]*Issue{}, fail: map[string]*failure{}}
	for _, name := range public {
		g.SetRepo(name, Repo{Issues: true})
	}
	return g
}

// SetRepo adds or changes a repo.
func (g *GitHub) SetRepo(name string, r Repo) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repos[name] = &r
}

// Fail makes calls that start with prefix ("POST repos/o/app/issues") fail
// with gh's stderr, until Heal.
func (g *GitHub) Fail(prefix, stderr string) { g.set(prefix, &failure{stderr: stderr}) }

// LoseAnswer is Fail for calls that GitHub carries out all the same.
func (g *GitHub) LoseAnswer(prefix string) {
	g.set(prefix, &failure{stderr: "connection reset by peer", after: true})
}

func (g *GitHub) set(prefix string, f *failure) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail[prefix] = f
}

// Heal ends every Fail and LoseAnswer.
func (g *GitHub) Heal() {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.fail)
}

// Add puts an issue in a repo, and returns its number.
func (g *GitHub) Add(repo string, i *Issue) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.add(repo, i).Number
}

func (g *GitHub) add(repo string, i *Issue) *Issue {
	i.Number = len(g.issues[repo]) + 1
	i.Repository, i.Created = "https://api.github.com/repos/"+repo, g.Now()
	if i.State == "" {
		i.State = "open"
	}
	if i.User.Login == "" {
		i.User.Login = User
	}
	g.issues[repo] = append(g.issues[repo], i)
	return i
}

// Issues is a copy of repo's.
func (g *GitHub) Issues(repo string) []Issue {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]Issue, len(g.issues[repo]))
	for n, i := range g.issues[repo] {
		out[n] = *i
		out[n].Comments = nil
		for _, c := range i.Comments {
			kept := *c
			out[n].Comments = append(out[n].Comments, &kept)
		}
	}
	return out
}

// Edit changes issue n of repo as someone on GitHub would.
func (g *GitHub) Edit(repo string, n int, change func(*Issue)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(g.issues[repo][n-1])
}

// Writes are the calls so far that weren't GETs, as "METHOD path".
func (g *GitHub) Writes() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, c := range g.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

// Calls is how many calls there were.
func (g *GitHub) Calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// LookPath implements execx.Runner.
func (g *GitHub) LookPath(file string) (string, error) { return file, nil }

// Run implements execx.Runner.
func (g *GitHub) Run(ctx context.Context, c *execx.Command) (*execx.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Path != "gh" || len(c.Args) < 6 || strings.Join(c.Args[:4], " ") != "api --hostname github.com --method" {
		return nil, fmt.Errorf("githubtest: unexpected command %s %v", c.Path, c.Args)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	call := c.Args[4] + " " + c.Args[5]
	g.calls = append(g.calls, call)
	for prefix, f := range g.fail {
		if strings.HasPrefix(call, prefix) {
			if f.after {
				_, _ = g.serve(c.Args[4], c.Args[5], c.Input)
			}
			return &execx.Result{ExitCode: 1, Stderr: f.stderr}, nil
		}
	}
	out, err := g.serve(c.Args[4], c.Args[5], c.Input)
	if err != nil {
		return &execx.Result{ExitCode: 1, Stderr: err.Error()}, nil
	}
	raw, err := json.Marshal(out)
	return &execx.Result{Stdout: string(raw)}, err
}

var (
	errNotFound = fmt.Errorf("gh: Not Found (HTTP 404)")
	route       = regexp.MustCompile(`^repos/([^/]+/[^/]+)(?:/issues(?:/(\d+)(/comments)?|/comments/(\d+))?)?$`)
)

func (g *GitHub) serve(method, target, input string) (any, error) {
	path, query, _ := strings.Cut(target, "?")
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	if path == "user" {
		return Account{User}, nil
	}
	m := route.FindStringSubmatch(path)
	if m == nil || g.repos[m[1]] == nil {
		return nil, errNotFound
	}
	in := map[string]string{}
	if input != "" {
		if err := json.Unmarshal([]byte(input), &in); err != nil {
			return nil, err
		}
	}
	repo := m[1]
	switch {
	case path == "repos/"+repo:
		return g.repos[repo], nil
	case m[4] != "":
		return g.editComment(repo, m[4], in["body"])
	case m[2] == "" && method == "POST":
		return g.add(repo, &Issue{Title: in["title"], Body: in["body"]}), nil
	case m[2] == "":
		return page(newestFirst(g.issues[repo]), q), nil
	}
	return g.serveIssue(repo, m[2], method, m[3] != "", in, q)
}

func (g *GitHub) serveIssue(repo, number, method string, comments bool, in map[string]string, q url.Values) (any, error) {
	n, _ := strconv.Atoi(number)
	if n < 1 || n > len(g.issues[repo]) {
		return nil, errNotFound
	}
	i := g.issues[repo][n-1]
	switch {
	case comments && method == "POST":
		g.nextID++
		c := &Comment{ID: g.nextID, Body: in["body"], User: Account{User}}
		i.Comments = append(i.Comments, c)
		return c, nil
	case comments:
		return page(i.Comments, q), nil
	case method == "PATCH":
		edit(i, in)
	}
	return i, nil
}

func edit(i *Issue, in map[string]string) {
	if title, ok := in["title"]; ok {
		i.Title = title
	}
	if state, ok := in["state"]; ok {
		i.State, i.Reason = state, in["state_reason"]
	}
}

func (g *GitHub) editComment(repo, id, body string) (any, error) {
	for _, i := range g.issues[repo] {
		for _, c := range i.Comments {
			if strconv.FormatInt(c.ID, 10) == id {
				c.Body = body
				return c, nil
			}
		}
	}
	return nil, errNotFound
}

func newestFirst(in []*Issue) []*Issue {
	out := make([]*Issue, 0, len(in))
	for n := len(in) - 1; n >= 0; n-- {
		out = append(out, in[n])
	}
	return out
}

func page[T any](rows []T, q url.Values) []T {
	size, _ := strconv.Atoi(q.Get("per_page"))
	n, _ := strconv.Atoi(q.Get("page"))
	from := min(max(n-1, 0)*size, len(rows))
	return rows[from:min(from+size, len(rows))]
}
