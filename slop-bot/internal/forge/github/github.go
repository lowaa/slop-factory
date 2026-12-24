// Package github is the GitHub forge, spoken to through the gh CLI, whose
// sign-in it uses.
package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

// Name is the forge as the config names it.
const Name = "github"

// host is the one host detected as GitHub from a remote alone. Others
// (GitHub Enterprise) are named by the repo's config.
const host = "github.com"

// listLimit bounds a branch's pull requests read: a branch reused for more
// than a few is rare, and the open one is among the newest.
const listLimit = 20

// Options configure a GitHub.
type Options struct {
	Runner execx.Runner
	// Bin is gh's executable; "" looks gh up on PATH.
	Bin string
}

// GitHub is the GitHub forge.
type GitHub struct{ o *Options }

// New is a GitHub over o.
func New(o *Options) *GitHub { return &GitHub{o: o} }

// Name implements forge.Forge.
func (*GitHub) Name() string { return Name }

// Detect implements forge.Forge: github.com, and its ssh.github.com.
func (*GitHub) Detect(r *forge.Remote) (*forge.Project, bool) {
	if r.Host != host && r.Host != "ssh."+host {
		return nil, false
	}
	return &forge.Project{Host: host, Path: r.Path}, true
}

// pullRequest is the fields of gh's JSON read.
type pullRequest struct {
	Number            int    `json:"number"`
	URL               string `json:"url"`
	State             string `json:"state"`
	HeadRefName       string `json:"headRefName"`
	HeadRefOID        string `json:"headRefOid"`
	BaseRefName       string `json:"baseRefName"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	HeadOwner         struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	Body                    string         `json:"body"`
	ClosingIssuesReferences []closingIssue `json:"closingIssuesReferences"`
}

// closingIssue is one entry of gh's closingIssuesReferences: the issue's
// number and the repository it belongs to.
type closingIssue struct {
	Number     int `json:"number"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
}

const fields = "number,url,state,headRefName,headRefOid,baseRefName,isCrossRepository,headRepositoryOwner"

// reviewFields adds the body and closing issues, which only a single review
// read needs.
const reviewFields = fields + ",body,closingIssuesReferences"

func (pr *pullRequest) review() *forge.Review {
	r := &forge.Review{URL: pr.URL, Number: pr.Number, Branch: pr.HeadRefName, Head: pr.HeadRefOID, Base: pr.BaseRefName, Body: pr.Body}
	switch pr.State {
	case "MERGED":
		r.State = forge.StateMerged
	case "CLOSED":
		r.State = forge.StateClosed
	default:
		r.State = forge.StateOpen
	}
	if pr.IsCrossRepository {
		// A fork's branch of the same name isn't the project's branch.
		r.Branch = pr.HeadOwner.Login + ":" + pr.HeadRefName
	}
	for _, ref := range pr.ClosingIssuesReferences {
		r.ClosingIssuesReferences = append(r.ClosingIssuesReferences, forge.IssueRef{
			Project: ref.Repository.Owner.Login + "/" + ref.Repository.Name,
			Number:  ref.Number,
		})
	}
	return r
}

// FindReview implements forge.Forge.
func (g *GitHub) FindReview(ctx context.Context, p *forge.Project, branch string) (*forge.Review, error) {
	if strings.TrimSpace(branch) == "" {
		return nil, fmt.Errorf("%w: refusing to list pull requests for a branch with no name", forge.ErrEmptyBranch)
	}
	out, err := g.gh(ctx, "pr", "list", "--repo", p.String(), "--head", branch, "--state", "all",
		"--limit", strconv.Itoa(listLimit), "--json", fields)
	if err != nil {
		return nil, err
	}
	var prs []pullRequest
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return nil, fmt.Errorf("github: reading gh pr list's output: %w", err)
	}
	// gh lists the newest first.
	var newest *forge.Review
	for i := range prs {
		if prs[i].IsCrossRepository {
			continue
		}
		r := prs[i].review()
		r.Project = p.Path
		if r.State == forge.StateOpen {
			return r, nil
		}
		if newest == nil {
			newest = r
		}
	}
	return newest, nil
}

// Review implements forge.Forge.
func (g *GitHub) Review(ctx context.Context, p *forge.Project, raw string) (*forge.Review, error) {
	n, err := pullNumber(p, raw)
	if err != nil {
		return nil, err
	}
	out, err := g.gh(ctx, "pr", "view", strconv.Itoa(n), "--repo", p.String(), "--json", reviewFields)
	if err != nil {
		if strings.Contains(err.Error(), "Could not resolve to a PullRequest") {
			return nil, fmt.Errorf("%w: %s", forge.ErrNotFound, raw)
		}
		return nil, err
	}
	var pr pullRequest
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return nil, fmt.Errorf("github: reading gh pr view's output: %w", err)
	}
	r := pr.review()
	r.Project = p.Path
	return r, nil
}

// pullNumber is the number of the pull request raw names, which must be
// https://<p's host>/<p's path>/pull/<n>, with anything after the number.
func pullNumber(p *forge.Project, raw string) (int, error) {
	notOurs := fmt.Errorf("%w: %s isn't a pull request of %s", forge.ErrNotThisProject, raw, p)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), p.Host) {
		return 0, notOurs
	}
	project, rest, ok := strings.Cut(strings.Trim(u.Path, "/"), "/pull/")
	if !ok || !strings.EqualFold(project, p.Path) {
		return 0, notOurs
	}
	num, _, _ := strings.Cut(rest, "/")
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		return 0, notOurs
	}
	return n, nil
}

func (g *GitHub) gh(ctx context.Context, args ...string) (string, error) {
	bin := g.o.Bin
	if bin == "" {
		var err error
		if bin, err = g.o.Runner.LookPath("gh"); err != nil {
			return "", fmt.Errorf("github: gh isn't installed: %w", err)
		}
	}
	res, err := g.o.Runner.Run(ctx, &execx.Command{Path: bin, Args: args})
	if err != nil {
		return "", fmt.Errorf("github: gh %s: %w", strings.Join(args[:2], " "), err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("github: gh %s exited %d: %s", strings.Join(args[:2], " "), res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return res.Stdout, nil
}
