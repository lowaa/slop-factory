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
	// Host and Project are the forge project Number or Branch is on
	// ("owner/repo"), the command's repository's when it names none.
	Host    string `json:"host,omitempty"`
	Project string `json:"project,omitempty"`
	Number  int    `json:"number,omitempty"`
	// Branch is the pull request's head branch: named, or the one the
	// command's directory is on.
	Branch  string `json:"branch,omitempty"`
	Unknown string `json:"unknown,omitempty"`
}

// forgeCLI is what the guard knows of a forge's command line tool.
type forgeCLI struct {
	// host is the forge the tool talks to when nothing names one.
	host string
	// mergeValues are the merge subcommand's options that take a
	// separate argument. Not shared: gh's -m is --merge, a switch, and
	// glab's is --message.
	mergeValues []string
	// env matches the variables that send the tool to another repository
	// or host than the command shows.
	env *regexp.Regexp
}

var (
	ghCLI = &forgeCLI{
		host: "github.com",
		mergeValues: []string{"-R", "--repo", "-b", "--body", "-F", "--body-file", "-t", "--subject",
			"-A", "--author-email", "--match-head-commit"},
		env: regexp.MustCompile(`\b(GH_REPO|GH_HOST)\b`),
	}
	glabCLI = &forgeCLI{
		host:        "gitlab.com",
		mergeValues: []string{"-R", "--repo", "-m", "--message", "--squash-message", "--sha"},
		env:         regexp.MustCompile(`\b(GITLAB_HOST|GL_HOST|GITLAB_REPO|GL_REPO)\b`),
	}
)

// envSet is the first of cli's variables the command mentions, "" when
// none: one set there sends the tool somewhere the guard can't follow.
func (s *scan) envSet(cli *forgeCLI) string {
	return cli.env.FindString(s.src)
}

// prTarget is the target of `gh pr merge` or `glab mr merge`, whose
// arguments after the subcommand are args, and whose -R anywhere is repo.
func (s *scan) prTarget(cli *forgeCLI, args []word, repo *word) *Target {
	i := firstPositional(args, cli.mergeValues)
	if i >= 0 && !args[i].ok {
		return &Target{Unknown: "the pull request it merges is computed"}
	}
	if i >= 0 && strings.Contains(args[i].val, "://") {
		return &Target{URL: args[i].val}
	}
	if v := s.envSet(cli); v != "" {
		return &Target{Unknown: "the command sets " + v + ", which can send it to another repository than the guard sees"}
	}
	host, project, unknown := s.project(cli, repo)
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
		return &Target{Host: host, Project: project, Branch: branch}
	}
	if unknown != "" {
		return &Target{Unknown: unknown}
	}
	a := args[i]
	if n, err := strconv.Atoi(strings.TrimPrefix(a.val, "#")); err == nil && n > 0 {
		return &Target{Host: host, Project: project, Number: n}
	}
	return &Target{Host: host, Project: project, Branch: a.val}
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
		case strings.HasPrefix(a.val, "-R"):
			// -R=o/r and -Ro/r, which pflag takes as -R's value.
			return &word{val: strings.TrimPrefix(a.val[2:], "="), ok: true}
		}
	}
	return nil
}

// project is the host and project a merge names (repo, [HOST/]OWNER/REPO,
// on cli's own host when it names none), or else those of the clone the
// command's directory is in; unknown says why they can't be told.
func (s *scan) project(cli *forgeCLI, repo *word) (host, project, unknown string) {
	if repo != nil {
		if !repo.ok {
			return "", "", "the repository it merges in is computed"
		}
		p := strings.ToLower(strings.Trim(repo.val, "/"))
		if segs := strings.Split(p, "/"); len(segs) >= 3 && strings.Contains(segs[0], ".") {
			return segs[0], strings.Join(segs[1:], "/"), ""
		}
		return cli.host, p, ""
	}
	if s.dirUnknown {
		return "", "", "it merges in the repository the command is in, which a computed cd hides"
	}
	out, err := s.gitHere("remote", "get-url", "origin")
	if err != nil {
		return "", "", "it merges in the repository the command is in, which has no origin to tell it by"
	}
	r, err := forge.ParseRemote(out)
	if err != nil {
		return "", "", "it merges in the repository the command is in, whose origin isn't a forge's"
	}
	host = strings.ToLower(r.Host)
	if host == "ssh.github.com" {
		// GitHub's SSH-over-443 host: its pull requests are github.com's,
		// as the GitHub forge reads it.
		host = "github.com"
	}
	return host, strings.ToLower(r.Path), ""
}

var (
	// restPRMerge is a REST pull request merge: GitHub's, or GitLab's merge
	// request merge.
	restPRMerge = regexp.MustCompile(`(?i)(?:^|/)repos/([^/?]+/[^/?]+)/pulls/([^/?]+)/merge/?(?:\?|$)`)
	restMRMerge = regexp.MustCompile(`(?i)(?:^|/)projects/([^/?]+)/merge_requests/([^/?]+)/merge/?(?:\?|$)`)
)

// ghAPITarget is the target of `gh api` (or `glab api`) on a REST merge
// endpoint, ep, sent to hostname when it is given.
func (s *scan) ghAPITarget(cli *forgeCLI, ep string, hostname *word) *Target {
	if v := s.envSet(cli); v != "" {
		return &Target{Unknown: "the command sets " + v + ", which can send it to another host than the guard sees"}
	}
	host := cli.host
	switch {
	case hostname != nil && !hostname.ok:
		return &Target{Unknown: "the host it merges on is computed"}
	case hostname != nil:
		host = strings.ToLower(hostname.val)
	case cli == glabCLI:
		// glab api talks to the host of the repository it runs in.
		if h, _, unknown := s.project(cli, nil); unknown == "" {
			host = h
		}
	}
	return s.apiTarget(cli, ep, host)
}

// urlTarget is the target of an HTTP client's request to raw, a merge
// endpoint's full URL.
func (s *scan) urlTarget(raw string) *Target {
	u, err := url.Parse(strings.SplitN(raw, "#", 2)[0])
	if err != nil || u.Host == "" {
		return &Target{Unknown: "it names no host"}
	}
	// api.github.com serves github.com; an enterprise or GitLab host
	// serves its API under its own name.
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "api.")
	return s.apiTarget(ghCLI, u.Path, host)
}

// apiTarget is the target of a REST merge endpoint, ep, on host.
func (s *scan) apiTarget(cli *forgeCLI, ep, host string) *Target {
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
		h, p, unknown := s.project(cli, nil)
		if unknown != "" {
			return &Target{Unknown: unknown}
		}
		host, project = h, p
	}
	return &Target{Host: host, Project: strings.ToLower(project), Number: n}
}

// PR is a pull request's project and number, read from its URL: a GitHub
// pull request or a GitLab merge request.
type PR struct {
	Host    string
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
		return PR{Host: strings.ToLower(u.Hostname()), Project: strings.ToLower(strings.Join(project, "/")), Number: n}, true
	}
	return PR{}, false
}

// on reports whether pr is on host, in project.
func (pr *PR) on(host, project string) bool {
	return host != "" && strings.EqualFold(host, pr.Host) && strings.EqualFold(project, pr.Project)
}
