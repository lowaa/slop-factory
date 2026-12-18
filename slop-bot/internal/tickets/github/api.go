package github

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

type api struct{ runner execx.Runner }

// Always supply both the host and project. gh's cwd and GH_REPO may
// identify an entirely different repo, especially under a supervisor.
func (a api) call(ctx context.Context, method, path string, body, out any) error {
	c := &execx.Command{Path: "gh", Args: []string{"api", "--hostname", "github.com", "--method", method, path}}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		c.Args = append(c.Args, "--input", "-")
		c.Input = string(raw)
	}
	res, err := a.runner.Run(ctx, c)
	if err != nil {
		return fmt.Errorf("github: %s %s: %w", method, path, err)
	}
	if res.ExitCode != 0 {
		if strings.Contains(res.Stderr, "HTTP 404") || strings.Contains(res.Stderr, "HTTP 410") {
			return fmt.Errorf("%w: %s", tickets.ErrNotFound, path)
		}
		return fmt.Errorf("github: %s %s: %s", method, path, strings.TrimSpace(res.Stderr))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(res.Stdout), out); err != nil {
		return fmt.Errorf("github: decoding %s: %w", path, err)
	}
	return nil
}

func pages[T any](ctx context.Context, a api, path string) ([]T, error) {
	var all []T
	for rows, err := range eachPage[T](ctx, a, path) {
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
	}
	return all, nil
}

// Keep at most a page of a project's history in memory. Count raw entries
// before filtering PRs, since they can fill a page on their own.
func eachPage[T any](ctx context.Context, a api, path string) iter.Seq2[[]T, error] {
	return func(yield func([]T, error) bool) {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		for page := 1; ; page++ {
			var rows []T
			err := a.call(ctx, "GET", path+sep+"per_page=100&page="+strconv.Itoa(page), nil, &rows)
			if !yield(rows, err) || err != nil || len(rows) < 100 {
				return
			}
		}
	}
}

type account struct {
	Login string `json:"login"`
}
type dependencySummary struct {
	TotalBlockedBy int `json:"total_blocked_by"`
	TotalBlocking  int `json:"total_blocking"`
}

type issue struct {
	Dependencies *dependencySummary `json:"issue_dependencies_summary"`
	ID           int64              `json:"id"`
	Number       int                `json:"number"`
	Repository   string             `json:"repository_url"`
	PullRequest  *struct{}          `json:"pull_request"`
	State        string             `json:"state"`
	Reason       string             `json:"state_reason"`
	Title        string             `json:"title"`
	Body         string             `json:"body"`
	Assignees    []account          `json:"assignees"`
	Comments     int                `json:"comments"`
	Created      time.Time          `json:"created_at"`
	Updated      time.Time          `json:"updated_at"`
}

func (i *issue) project() string {
	const prefix = "https://api.github.com/repos/"
	path, ok := strings.CutPrefix(i.Repository, prefix)
	if !ok {
		return ""
	}
	return strings.ToLower(path)
}

func (i *issue) check(r *repo, n int) error {
	if i.PullRequest != nil || (n != 0 && i.Number != n) || i.project() != r.project {
		return fmt.Errorf("%w: expected an issue in %s, got %s#%d", tickets.ErrNotFound, r.project, i.project(), i.Number)
	}
	if i.ID <= 0 || i.Number <= 0 || i.Title == "" || (i.State != "open" && i.State != "closed") {
		return fmt.Errorf("github: invalid issue in %s", r.project)
	}
	return nil
}

func (i *issue) assignee() tickets.UserID {
	if len(i.Assignees) != 1 {
		return ""
	}
	return tickets.UserID(strings.ToLower(i.Assignees[0].Login))
}

func (i *issue) closed() tickets.Status {
	if i.State == "open" {
		return ""
	}
	if i.Reason == "completed" {
		return tickets.StatusDone
	}
	return tickets.StatusCancelled
}

type repo struct {
	name, project string
	since         time.Time
}

func (r *repo) issues() string    { return "repos/" + r.project + "/issues" }
func (r *repo) path(n int) string { return r.issues() + "/" + strconv.Itoa(n) }
func (r *repo) query() string {
	path := r.issues() + "?state=all&sort=created&direction=asc"
	if !r.since.IsZero() {
		path += "&since=" + url.QueryEscape(r.since.UTC().Format(time.RFC3339))
	}
	return path
}
