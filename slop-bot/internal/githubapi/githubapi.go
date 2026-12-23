// Package githubapi calls GitHub.com's REST API through the gh CLI, whose
// sign-in it uses.
package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"regexp"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

var (
	// ErrRefused is GitHub's answer that the call can't succeed as made.
	// Any other failure may pass by itself.
	ErrRefused = errors.New("GitHub refused it")
	// ErrNotFound is a refusal for what isn't there, or that this login may
	// not see: GitHub doesn't tell the two apart.
	ErrNotFound = fmt.Errorf("%w: not found", ErrRefused)
	// ErrNoProject is a repo that isn't on GitHub.com, or doesn't say where.
	ErrNoProject = errors.New("the repo has no GitHub.com project")
)

// Host is the only GitHub this package calls.
const Host = "github.com"

// Client calls the API.
type Client struct{ Runner execx.Runner }

var httpStatus = regexp.MustCompile(`\(HTTP (\d{3})\)|HTTP (\d{3})`)

// Call makes one call, with body as JSON when it isn't nil, and reads the
// answer into out unless that is nil. It always names the host: gh's cwd and
// GH_REPO may identify an entirely different repo, especially under a
// supervisor.
func (c *Client) Call(ctx context.Context, method, path string, body, out any) error {
	cmd := &execx.Command{Path: "gh", Args: []string{"api", "--hostname", Host, "--method", method, path}}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		cmd.Args = append(cmd.Args, "--input", "-")
		cmd.Input = string(raw)
	}
	res, err := c.Runner.Run(ctx, cmd)
	if err != nil {
		return fmt.Errorf("github: %s %s: %w", method, path, err)
	}
	if res.ExitCode != 0 {
		return failure(method, path, strings.TrimSpace(res.Stderr))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(res.Stdout), out); err != nil {
		return fmt.Errorf("github: decoding %s: %w", path, err)
	}
	return nil
}

func failure(method, path, stderr string) error {
	status := ""
	if m := httpStatus.FindStringSubmatch(stderr); m != nil {
		status = m[1] + m[2]
	}
	switch {
	case status == "404", status == "410":
		return fmt.Errorf("github: %s %s: %w: %s", method, path, ErrNotFound, stderr)
	// A 403 is also how GitHub answers one call too many.
	case strings.Contains(strings.ToLower(stderr), "rate limit"), status == "429", status == "408":
	case strings.HasPrefix(status, "4"):
		return fmt.Errorf("github: %s %s: %w: %s", method, path, ErrRefused, stderr)
	}
	return fmt.Errorf("github: %s %s: %s", method, path, stderr)
}

// Caller makes calls: a Client, or a wrapper with errors of its own.
type Caller interface {
	Call(ctx context.Context, method, path string, body, out any) error
}

// PageSize is how many entries a page has, the most GitHub gives.
const PageSize = 100

// EachPage reads path's list a page at a time, so that a long history is
// never all in memory.
func EachPage[T any](ctx context.Context, c Caller, path string) iter.Seq2[[]T, error] {
	return func(yield func([]T, error) bool) {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		for page := 1; ; page++ {
			var rows []T
			err := c.Call(ctx, "GET", path+sep+"per_page="+strconv.Itoa(PageSize)+"&page="+strconv.Itoa(page), nil, &rows)
			if !yield(rows, err) || err != nil || len(rows) < PageSize {
				return
			}
		}
	}
}

// Pages is the whole of path's list.
func Pages[T any](ctx context.Context, c Caller, path string) ([]T, error) {
	var all []T
	for rows, err := range EachPage[T](ctx, c, path) {
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
	}
	return all, nil
}

// Git runs git (gitx.Git).
type Git interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// Projects says where repos are on GitHub.com.
type Projects struct {
	Git    Git
	Forges *forge.Set
}

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9_.-]+$`)

// Of is r's project, owner/name in lowercase: the one its config names, or
// else its origin remote's.
func (p *Projects) Of(ctx context.Context, r *config.Repo) (string, error) {
	if r.Forge == forge.None {
		return "", fmt.Errorf("%w: %s: its config says it has no forge", ErrNoProject, r.Name)
	}
	project := r.Project
	if project == "" {
		raw, err := p.Git.Run(ctx, r.Path, "remote", "get-url", "origin")
		if err != nil {
			return "", fmt.Errorf("%w: %s: set project to owner/repo: %w", ErrNoProject, r.Name, err)
		}
		_, at, err := p.Forges.Resolve(strings.TrimSpace(raw), r.ForgeSetting())
		if err != nil {
			return "", fmt.Errorf("%w: %s: %w", ErrNoProject, r.Name, err)
		}
		if at.Host != Host {
			return "", fmt.Errorf("%w: %s: unsupported host %q", ErrNoProject, r.Name, at.Host)
		}
		project = at.Path
	}
	project = strings.ToLower(project)
	if !projectName.MatchString(project) || strings.HasSuffix(project, "/.") || strings.HasSuffix(project, "/..") {
		return "", fmt.Errorf("%w: %s: invalid project %q, expected owner/repo", ErrNoProject, r.Name, project)
	}
	return project, nil
}
