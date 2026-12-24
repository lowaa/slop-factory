package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// api is GitHub's, with what isn't there as the ticket rules' own error.
type api struct{ client githubapi.Client }

// Call implements githubapi.Caller.
func (a api) Call(ctx context.Context, method, path string, body, out any) error {
	err := a.client.Call(ctx, method, path, body, out)
	if errors.Is(err, githubapi.ErrNotFound) {
		return fmt.Errorf("%w: %w", tickets.ErrNotFound, err)
	}
	if errors.Is(err, githubapi.ErrRefused) {
		return fmt.Errorf("%w: %w", tickets.ErrNotPermitted, err)
	}
	return err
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
