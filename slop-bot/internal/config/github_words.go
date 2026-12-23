package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// KeyGitHubCommentAuthors is the list of GitHub logins whose words are
// passed to agents; each repo may override it (Repo.GitHubCommentAuthors).
const KeyGitHubCommentAuthors = "web.github_comment_authors"

// githubRoles are the author_association values whose words are passed on
// while no list is set: people the repository's owner let in. Anyone at all
// can write on a public repository.
var githubRoles = []string{"OWNER", "MEMBER", "COLLABORATOR"}

// githubGhost is the login GitHub shows for a deleted account. Whoever wrote
// under it can no longer be told apart, so no list can name them.
const githubGhost = "ghost"

// githubLogin is a GitHub login, or an app's bot account ("name[bot]").
var githubLogin = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}(\[bot\])?$`)

// PassesGitHubWords reports whether the words login wrote on project
// ("owner/name") are passed to agents. It is the one place that decides,
// for every way GitHub text comes in. It decides what an agent may read,
// never what anyone may do: passed words are still an untrusted notice.
//
// association is GitHub's author_association for login's text, which
// decides only while no list is set for project.
func (c *Config) PassesGitHubWords(project, login, association string) bool {
	if strings.EqualFold(login, githubGhost) {
		return false
	}
	list, _ := c.GitHubCommentAuthors(project)
	if list == nil {
		return slices.Contains(githubRoles, association)
	}
	return login != "" && slices.ContainsFunc(*list, func(l string) bool { return strings.EqualFold(l, login) })
}

// GitHubCommentAuthors is the list in force for project, and the repo whose
// override it is ("" for web's): nil while neither sets one.
func (c *Config) GitHubCommentAuthors(project string) (*[]string, string) {
	for i := range c.Repos {
		r := &c.Repos[i]
		if r.GitHubCommentAuthors != nil && project != "" && strings.EqualFold(strings.TrimSpace(r.Project), project) {
			return r.GitHubCommentAuthors, r.Name
		}
	}
	return c.Web.GitHubCommentAuthors, ""
}

// CommentAuthors is one list of whose GitHub words are passed on.
type CommentAuthors struct {
	// Repo is the repo whose own list it is, "" for web's.
	Repo string
	// Logins is nil while unset: GitHub's roles decide.
	Logins *[]string
	Source Source
}

// CommentAuthorLists are web's list, then each repo's own, as they run.
func (c *Config) CommentAuthorLists() []CommentAuthors {
	web := CommentAuthors{Logins: c.Web.GitHubCommentAuthors, Source: FromDefault}
	if c.set[KeyGitHubCommentAuthors] {
		web.Source = FromFile
	}
	out := []CommentAuthors{web}
	for _, r := range c.Repos {
		if r.GitHubCommentAuthors != nil {
			out = append(out, CommentAuthors{Repo: r.Name, Logins: r.GitHubCommentAuthors, Source: FromFile})
		}
	}
	return out
}

// Key is the list's config key.
func (a *CommentAuthors) Key() string {
	if a.Repo == "" {
		return KeyGitHubCommentAuthors
	}
	return repoCommentAuthorsKey(a.Repo)
}

func validateGitHubLogins(v *validation, key string, list *[]string) {
	if list == nil {
		return
	}
	for i, login := range *list {
		switch {
		case strings.EqualFold(login, githubGhost):
			v.add("%s[%d]: %q is GitHub's stand-in for a deleted account, which can't be told apart from any other", key, i, login)
		case !githubLogin.MatchString(login):
			v.add("%s[%d]: %q isn't a GitHub login (write it without the @)", key, i, login)
		}
	}
}

// commentAuthorsValue is list as Effective and a reload show it.
func commentAuthorsValue(list *[]string) string {
	if list == nil {
		return ""
	}
	return strings.Join(*list, ", ")
}

func commentAuthorsNote(list *[]string) string {
	switch {
	case list == nil:
		return "GitHub's owners, members and collaborators"
	case len(*list) == 0:
		return "nobody's words"
	}
	return "only these logins' words"
}

// repoCommentAuthorsKey is repo's override as a key. It isn't under
// "repos.", so a reload that changes only it doesn't count as changing the
// repo, which agents may be working in.
func repoCommentAuthorsKey(repo string) string {
	return fmt.Sprintf("repos[%s].github_comment_authors", repo)
}

// commentAuthorChanges are the reload's changes to the lists.
func commentAuthorChanges(base, next *Config) []Change {
	var out []Change
	// A repo without its own list goes by web's, so that is what its unset
	// value reads as.
	add := func(key, unset string, old, now *[]string) {
		if (old == nil) != (now == nil) || (old != nil && !slices.Equal(*old, *now)) {
			out = append(out, Change{Key: key, What: Changed, Old: shownAuthors(old, unset), New: shownAuthors(now, unset)})
		}
	}
	add(KeyGitHubCommentAuthors, "", base.Web.GitHubCommentAuthors, next.Web.GitHubCommentAuthors)
	was := map[string]*[]string{}
	for _, r := range base.Repos {
		was[r.Name] = r.GitHubCommentAuthors
	}
	for _, r := range next.Repos {
		add(repoCommentAuthorsKey(r.Name), "(as "+KeyGitHubCommentAuthors+")", was[r.Name], r.GitHubCommentAuthors)
	}
	return out
}

func shownAuthors(list *[]string, unset string) string {
	switch {
	case list == nil && unset != "":
		return unset
	case list == nil || len(*list) == 0:
		return "(" + commentAuthorsNote(list) + ")"
	}
	return commentAuthorsValue(list)
}

// withoutCommentAuthors is repos with their overrides left out: what a
// reload compares to tell whether a repo itself changed.
func withoutCommentAuthors(repos []Repo) []Repo {
	out := slices.Clone(repos)
	for i := range out {
		out[i].GitHubCommentAuthors = nil
	}
	return out
}
