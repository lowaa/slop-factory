// Package forge is where a repo's code is reviewed: the service that hosts
// its remote and the review (pull request, merge request) a branch is
// merged through. slop-bot speaks to every forge through Forge, so nothing
// outside an adapter knows which one a repo is on.
package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// None is the config's word for a repo with no forge: its reviews aren't
// looked up.
const None = "none"

var (
	// ErrNotThisProject is a review URL that isn't the given project's: on
	// another host or project, or not a review's URL at all.
	ErrNotThisProject = errors.New("forge: not a review of this project")
	// ErrNotFound is a review URL of the project that names no review.
	ErrNotFound = errors.New("forge: no such review")
	// ErrNotRemote is a remote that isn't a network URL: a local path.
	ErrNotRemote = errors.New("forge: not a network remote")
	// ErrEmptyBranch is a review lookup with no branch: listing PRs with an
	// empty head would return the newest PRs, not this ticket's.
	ErrEmptyBranch = errors.New("forge: empty branch")
)

// State is a review's state, the same words for every forge.
type State string

// The states a review can be in.
const (
	StateOpen   State = "open"
	StateMerged State = "merged"
	StateClosed State = "closed"
)

// IssueRef is an issue in a project on the forge.
type IssueRef struct {
	// Project is the issue's project path, owner/name.
	Project string
	// Number is the issue's number in that project.
	Number int
}

// Review is one review of a branch.
type Review struct {
	URL    string
	Number int
	State  State
	// Branch is the branch it merges. One from another project (a fork)
	// isn't the project's branch, and is qualified so it matches none of
	// them.
	Branch string
	// Head is the id of the last commit on it, as the forge has it; for a
	// merged review, the last one merged.
	Head string
	// Base is the branch it merges into.
	Base string
	// Project is the review's project path, owner/name.
	Project string
	// Body is the review's description text.
	Body string
	// ClosingIssuesReferences are the issues the review says it closes.
	ClosingIssuesReferences []IssueRef
}

// CheckRun is one check run on a review's head commit.
type CheckRun struct {
	Name string
	// ID is the run's id on the forge, when the forge gives one. A re-run
	// of a check on the same commit is a new run with a new id, so notices
	// dedupe by id rather than by check name alone. "" when unknown.
	ID         string
	Status     string
	Conclusion string
	URL        string
	// Completed is true once the run has finished; only finished runs are
	// actionable, and a run in progress is ignored until it completes.
	Completed bool
}

// Project is a repository on a forge.
type Project struct {
	// Host is the forge's host name, e.g. github.com.
	Host string
	// Path is the project's path on the host, e.g. owner/name.
	Path string
}

func (p *Project) String() string { return p.Host + "/" + p.Path }

// Forge is one kind of forge.
type Forge interface {
	// Name is the forge as the config names it.
	Name() string
	// Detect is the project remote names, ok false when remote isn't on
	// this forge's hosts.
	Detect(remote *Remote) (*Project, bool)
	// FindReview is branch's review: its open one, or else its most recent.
	// Nil, with no error, when it has none. An empty or whitespace branch is
	// ErrEmptyBranch: it is not a lookup.
	FindReview(ctx context.Context, p *Project, branch string) (*Review, error)
	// ReviewURL is the URL of p's review number n.
	ReviewURL(p *Project, n int) string
	// Review is the review url names, which must be p's
	// (ErrNotThisProject otherwise, and ErrNotFound when it isn't there).
	Review(ctx context.Context, p *Project, url string) (*Review, error)
	// Checks reads the check runs on r's current head commit. Runs left
	// from an earlier commit are ignored.
	Checks(ctx context.Context, p *Project, r *Review) ([]CheckRun, error)
	// RequiredChecks is the check names a review into branch must pass, as
	// the forge's own setting gives them; configured is false when the
	// forge has no required-check setting for the branch.
	RequiredChecks(ctx context.Context, p *Project, branch string) (checks []string, configured bool, err error)
}

// Remote is a git remote's URL, taken apart.
type Remote struct {
	Host string
	// Path is the repository's path on the host, without a leading slash or
	// a trailing ".git".
	Path string
}

// ParseRemote reads a git remote URL: https://host/path, ssh://user@host/path,
// git://host/path, or the scp-like user@host:path.
func ParseRemote(raw string) (*Remote, error) {
	raw = strings.TrimSpace(raw)
	var host, path string
	switch {
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("forge: remote %q: %w", raw, err)
		}
		if u.Scheme == "file" {
			return nil, fmt.Errorf("%w: %s", ErrNotRemote, raw)
		}
		host, path = u.Hostname(), u.Path
	case scpLike(raw):
		// git's own rule: a colon before any slash makes it [user@]host:path.
		hostPart, p, _ := strings.Cut(raw, ":")
		if i := strings.LastIndex(hostPart, "@"); i >= 0 {
			hostPart = hostPart[i+1:]
		}
		host, path = hostPart, p
	default:
		return nil, fmt.Errorf("%w: %s", ErrNotRemote, raw)
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || path == "" {
		return nil, fmt.Errorf("forge: remote %q: want a host and a path", raw)
	}
	return &Remote{Host: strings.ToLower(host), Path: path}, nil
}

func scpLike(raw string) bool {
	colon := strings.Index(raw, ":")
	slash := strings.Index(raw, "/")
	return colon > 0 && (slash < 0 || colon < slash)
}

// Set is the forges this build knows, by name.
type Set struct{ forges []Forge }

// NewSet is a Set of forges, whose names must differ.
func NewSet(forges ...Forge) *Set { return &Set{forges: forges} }

// Names are the forges' names.
func (s *Set) Names() []string {
	out := make([]string, 0, len(s.forges))
	for _, f := range s.forges {
		out = append(out, f.Name())
	}
	return out
}

// Lookup is the forge named name.
func (s *Set) Lookup(name string) (Forge, bool) {
	i := slices.IndexFunc(s.forges, func(f Forge) bool { return f.Name() == name })
	if i < 0 {
		return nil, false
	}
	return s.forges[i], true
}

// Setting is what a repo's config says of its forge.
type Setting struct {
	// Forge names the forge, None for none; "" detects it from the remote.
	Forge string
	// Project, when set, is the project's path on the forge's host, for a
	// remote that doesn't say it.
	Project string
}

// Resolve is the forge and project of a repo with remote's URL (raw, ""
// for a repo with none) and setting s. Nil, with an error saying why, when
// it has none.
func (s *Set) Resolve(raw string, st *Setting) (Forge, *Project, error) {
	if st.Forge == None {
		return nil, nil, errors.New("forge: the repo's config says it has none")
	}
	var remote *Remote
	if raw != "" {
		var err error
		if remote, err = ParseRemote(raw); err != nil {
			return nil, nil, err
		}
	}
	if st.Forge == "" {
		return s.detect(remote, st.Project)
	}
	f, ok := s.Lookup(st.Forge)
	if !ok {
		return nil, nil, fmt.Errorf("forge: unknown forge %q (known: %s)", st.Forge, strings.Join(s.Names(), ", "))
	}
	if remote == nil {
		return nil, nil, errors.New("forge: the repo has no origin remote to find its host by")
	}
	p := &Project{Host: remote.Host, Path: remote.Path}
	if st.Project != "" {
		p.Path = st.Project
	}
	return f, p, nil
}

func (s *Set) detect(remote *Remote, project string) (Forge, *Project, error) {
	if remote == nil {
		return nil, nil, errors.New("forge: the repo has no origin remote")
	}
	for _, f := range s.forges {
		if p, ok := f.Detect(remote); ok {
			if project != "" {
				p.Path = project
			}
			return f, p, nil
		}
	}
	return nil, nil, fmt.Errorf("forge: no known forge at %s (set the repo's forge in the config)", remote.Host)
}
