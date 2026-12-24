package mergeguard

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

// Target is the pull request a merge is of, as far as the command says.
// Exactly one of URL, Number and Branch is set, or Unknown says why none
// can be told.
type Target struct {
	// URL is a pull request named by its URL.
	URL string `json:"url,omitempty"`
	// Project is the forge project Number or Branch is on ("owner/repo",
	// maybe with the host first), the command's repository's when it names
	// none.
	Project string `json:"project,omitempty"`
	Number  int    `json:"number,omitempty"`
	// Branch is the pull request's head branch: named, or the one the
	// command's directory is on.
	Branch  string `json:"branch,omitempty"`
	Unknown string `json:"unknown,omitempty"`
}

// ghMergeValueOptions are `gh pr merge`'s and `glab mr merge`'s options
// that take a separate argument.
var ghMergeValueOptions = []string{
	"-R", "--repo", "-b", "--body", "-F", "--body-file", "-t", "--subject", "-A", "--author-email",
	"--match-head-commit", "-m", "--message", "--squash-message", "--sha",
}

// prTarget is the target of `gh pr merge` or `glab mr merge`, whose
// arguments after the subcommand are args, and whose -R anywhere is repo.
func (s *scan) prTarget(args []word, repo *word) *Target {
	project, unknown := s.project(repo)
	i := firstPositional(args, ghMergeValueOptions)
	if i < 0 {
		if s.unsure() {
			return &Target{Unknown: "it merges the pull request of the branch the command is on, which the guard can't see after a checkout or a computed cd"}
		}
		if unknown != "" {
			return &Target{Unknown: unknown}
		}
		out, err := s.gitHere("symbolic-ref", "--quiet", "--short", "HEAD")
		branch := strings.TrimSpace(out)
		if err != nil || branch == "" {
			return &Target{Unknown: "it merges the pull request of the branch the command is on, and it is on none"}
		}
		return &Target{Project: project, Branch: branch}
	}
	a := args[i]
	switch {
	case !a.ok:
		return &Target{Unknown: "the pull request it merges is computed"}
	case strings.Contains(a.val, "://"):
		return &Target{URL: a.val}
	case unknown != "":
		return &Target{Unknown: unknown}
	}
	if n, err := strconv.Atoi(strings.TrimPrefix(a.val, "#")); err == nil && n > 0 {
		return &Target{Project: project, Number: n}
	}
	return &Target{Project: project, Branch: a.val}
}

// gitHere runs a read-only git query in the command's directory, as
// pushCheck.git does: with no git, or no absolute directory, there is
// nothing safe to ask.
func (s *scan) gitHere(args ...string) (string, error) {
	if s.c.git == nil || !strings.HasPrefix(s.dir, "/") {
		return "", errNoRepo
	}
	return s.c.git.Run(s.ctx, s.dir, args...)
}

// repoOption is the value of a -R/--repo among args, nil when there is none.
func repoOption(args []word) *word {
	for i, a := range args {
		switch {
		case !a.ok:
		case (a.val == "-R" || a.val == "--repo") && i+1 < len(args):
			return &args[i+1]
		case strings.HasPrefix(a.val, "--repo="):
			return &word{val: strings.TrimPrefix(a.val, "--repo="), ok: true}
		}
	}
	return nil
}

// project is the project a merge names (repo), or else the one the
// command's directory is a clone of; unknown says why it can't be told.
func (s *scan) project(repo *word) (project, unknown string) {
	if repo != nil {
		if !repo.ok {
			return "", "the repository it merges in is computed"
		}
		return strings.ToLower(strings.Trim(repo.val, "/")), ""
	}
	if s.dirUnknown {
		return "", "it merges in the repository the command is in, which a computed cd hides"
	}
	out, err := s.gitHere("remote", "get-url", "origin")
	if err != nil {
		return "", "it merges in the repository the command is in, which has no origin to tell it by"
	}
	r, err := forge.ParseRemote(out)
	if err != nil {
		return "", "it merges in the repository the command is in, whose origin isn't a forge's"
	}
	return strings.ToLower(r.Path), ""
}

var (
	// restPRMerge is a REST pull request merge: GitHub's, or GitLab's merge
	// request merge.
	restPRMerge = regexp.MustCompile(`(?i)(?:^|/)repos/([^/?]+/[^/?]+)/pulls/([^/?]+)/merge/?(?:\?|$)`)
	restMRMerge = regexp.MustCompile(`(?i)(?:^|/)projects/([^/?]+)/merge_requests/([^/?]+)/merge/?(?:\?|$)`)
)

// apiTarget is the target of a REST merge endpoint, ep.
func (s *scan) apiTarget(ep string) *Target {
	ep = strings.SplitN(ep, "#", 2)[0]
	project, number := "", ""
	if m := restPRMerge.FindStringSubmatch(ep); m != nil {
		project, number = m[1], m[2]
	} else if m := restMRMerge.FindStringSubmatch(ep); m != nil {
		p, err := url.PathUnescape(m[1])
		if err != nil || !strings.Contains(p, "/") {
			return &Target{Unknown: "it names the project by its id, not its path"}
		}
		project, number = p, m[2]
	} else {
		return &Target{Unknown: "it merges a branch, not a pull request"}
	}
	n, err := strconv.Atoi(number)
	if err != nil || n <= 0 {
		return &Target{Unknown: "the pull request it merges is computed"}
	}
	if strings.EqualFold(project, "{owner}/{repo}") || strings.EqualFold(project, ":owner/:repo") {
		p, unknown := s.project(nil)
		if unknown != "" {
			return &Target{Unknown: unknown}
		}
		project = p
	}
	return &Target{Project: strings.ToLower(project), Number: n}
}

// PR is a pull request's project and number, read from its URL: a GitHub
// pull request or a GitLab merge request.
type PR struct {
	Project string
	Number  int
}

// ParsePR reads raw, a pull request's URL; false when it isn't one.
func ParsePR(raw string) (PR, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return PR{}, false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 1; i+1 < len(segs); i++ {
		if segs[i] != "pull" && segs[i] != "pulls" && segs[i] != "merge_requests" {
			continue
		}
		n, err := strconv.Atoi(segs[i+1])
		if err != nil || n <= 0 {
			continue
		}
		project := segs[:i]
		if len(project) > 0 && project[len(project)-1] == "-" {
			project = project[:len(project)-1]
		}
		if len(project) < 2 {
			return PR{}, false
		}
		return PR{Project: strings.ToLower(strings.Join(project, "/")), Number: n}, true
	}
	return PR{}, false
}

// sameProject reports whether a and b are the same project, one maybe
// with its host first (gh's -R HOST/OWNER/REPO).
func sameProject(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == b {
		return true
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	host, ok := strings.CutSuffix(a, "/"+b)
	return ok && host != "" && !strings.Contains(host, "/") && strings.Contains(host, ".")
}
