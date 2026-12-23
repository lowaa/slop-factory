package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wordsRepos = `repos:
  - {name: app, path: /src/app, project: Owner/App}
  - {name: quiet, path: /src/quiet, project: owner/quiet, github_comment_authors: []}
  - {name: open, path: /src/open, project: owner/open, github_comment_authors: [Outsider]}
`

func TestWhoseGitHubWordsPass(t *testing.T) {
	t.Parallel()
	type author struct{ project, login, association string }
	for name, c := range map[string]struct {
		yml  string
		pass []author
		not  []author
	}{
		"not set: GitHub's roles": {
			yml: wordsRepos,
			pass: []author{
				{"owner/app", "ann", "OWNER"}, {"owner/app", "ann", "MEMBER"}, {"owner/app", "ann", "COLLABORATOR"},
				{"other/repo", "ann", "COLLABORATOR"}, {"", "", "MEMBER"},
			},
			not: []author{
				{"owner/app", "ann", "CONTRIBUTOR"}, {"owner/app", "ann", "FIRST_TIME_CONTRIBUTOR"}, {"owner/app", "ann", "NONE"},
				{"owner/app", "ann", ""}, {"owner/app", "ghost", "OWNER"}, {"owner/app", "GHOST", "MEMBER"},
			},
		},
		"set: only the list, in any case": {
			yml:  "web: {github_comment_authors: [Bea, 'dependabot[bot]']}\n" + wordsRepos,
			pass: []author{{"owner/app", "bea", "NONE"}, {"OWNER/APP", "BEA", ""}, {"other/repo", "Bea", "NONE"}, {"owner/app", "Dependabot[bot]", "NONE"}},
			not:  []author{{"owner/app", "ann", "OWNER"}, {"owner/app", "be", "NONE"}, {"owner/app", "bear", "NONE"}, {"owner/app", "", "OWNER"}},
		},
		"empty: nobody": {
			yml: "web: {github_comment_authors: []}\n" + wordsRepos,
			not: []author{{"owner/app", "ann", "OWNER"}, {"owner/app", "bea", "MEMBER"}},
		},
		"a repo's list replaces web's": {
			yml:  "web: {github_comment_authors: [bea]}\n" + wordsRepos,
			pass: []author{{"owner/app", "bea", "NONE"}, {"owner/open", "outsider", "NONE"}, {"Owner/Open", "OUTSIDER", "NONE"}},
			not:  []author{{"owner/open", "bea", "OWNER"}, {"owner/quiet", "bea", "OWNER"}, {"owner/quiet", "outsider", "OWNER"}, {"owner/app", "outsider", "NONE"}},
		},
		"a repo's list without web's": {
			yml:  wordsRepos,
			pass: []author{{"owner/open", "outsider", "NONE"}},
			not:  []author{{"owner/open", "ann", "OWNER"}, {"owner/quiet", "ann", "OWNER"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := parse(t, c.yml)
			require.NoError(t, err)
			for _, a := range c.pass {
				assert.True(t, cfg.PassesGitHubWords(a.project, a.login, a.association), "%+v", a)
			}
			for _, a := range c.not {
				assert.False(t, cfg.PassesGitHubWords(a.project, a.login, a.association), "%+v", a)
			}
		})
	}
}

// A renamed account is known by its new login only: its old one, which
// someone else may take, matches whoever holds it now.
func TestARenamedAccountMatchesByItsLoginNow(t *testing.T) {
	t.Parallel()
	cfg, err := parse(t, "web: {github_comment_authors: [old-name]}\n")
	require.NoError(t, err)
	assert.False(t, cfg.PassesGitHubWords("owner/app", "new-name", "COLLABORATOR"))
	assert.True(t, cfg.PassesGitHubWords("owner/app", "old-name", "NONE"))
}

func TestGitHubCommentAuthorsMustBeLogins(t *testing.T) {
	t.Parallel()
	for yml, want := range map[string]string{
		"web: {github_comment_authors: [ghost]}\n":                                    "web.github_comment_authors[0]: \"ghost\" is GitHub's stand-in for a deleted account",
		"web: {github_comment_authors: [ok, '@bea']}\n":                               "web.github_comment_authors[1]: \"@bea\" isn't a GitHub login",
		"web: {github_comment_authors: ['']}\n":                                       "web.github_comment_authors[0]: \"\" isn't a GitHub login",
		"repos: [{name: a, path: /a, github_comment_authors: [bea]}]":                 "repos[0].github_comment_authors: set repos[0].project (owner/name)",
		"repos: [{name: a, path: /a, project: o/a, github_comment_authors: [Ghost]}]": "repos[0].github_comment_authors[0]: \"Ghost\" is GitHub's stand-in",
		"repos: [{name: a, path: /a, project: o/a, github_comment_authors: [a b]}]":   "repos[0].github_comment_authors[0]: \"a b\" isn't a GitHub login",
	} {
		_, err := parse(t, yml)
		assert.ErrorContains(t, err, want, yml)
	}
}

func TestEffectiveShowsTheListsAndWhereTheyCameFrom(t *testing.T) {
	t.Parallel()
	settings := func(yml string) map[string]Setting {
		t.Helper()
		cfg, err := parse(t, yml)
		require.NoError(t, err)
		out := map[string]Setting{}
		for _, s := range cfg.Effective() {
			out[s.Key] = s
		}
		return out
	}
	none := settings(wordsRepos)
	assert.Equal(t, Setting{Key: KeyGitHubCommentAuthors, Source: FromDefault, Note: "GitHub's owners, members and collaborators"}, none[KeyGitHubCommentAuthors])
	assert.Equal(t, Setting{Key: "repos[quiet].github_comment_authors", Source: FromFile, Note: "nobody's words"}, none["repos[quiet].github_comment_authors"])
	assert.Equal(t, Setting{Key: "repos[open].github_comment_authors", Value: "Outsider", Source: FromFile, Note: "only these logins' words"}, none["repos[open].github_comment_authors"])
	assert.NotContains(t, none, "repos[app].github_comment_authors", "a repo without its own list has no row")

	set := settings("web: {github_comment_authors: [bea, carl]}\n")
	assert.Equal(t, Setting{Key: KeyGitHubCommentAuthors, Value: "bea, carl", Source: FromFile, Note: "only these logins' words"}, set[KeyGitHubCommentAuthors])
}

func TestAReloadAppliesTheLists(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"", "ticketing: {system: github}\n"} {
		c, err := parse(t, system+wordsRepos)
		require.NoError(t, err)
		next, err := parse(t, system+"web: {github_comment_authors: [bea]}\n"+`repos:
  - {name: app, path: /src/app, project: Owner/App, github_comment_authors: [carl]}
  - {name: quiet, path: /src/quiet, project: owner/quiet, github_comment_authors: []}
  - {name: open, path: /src/open, project: owner/open}
`)
		require.NoError(t, err)
		r, err := c.Reload(next)
		require.NoError(t, err, system)
		assert.Equal(t, []Change{
			{Key: KeyGitHubCommentAuthors, What: Changed, Old: "(GitHub's owners, members and collaborators)", New: "bea"},
			{Key: "repos[app].github_comment_authors", What: Changed, Old: "(as web.github_comment_authors)", New: "carl"},
			{Key: "repos[open].github_comment_authors", What: Changed, Old: "Outsider", New: "(as web.github_comment_authors)"},
		}, r.Applied, system)
		assert.Empty(t, r.Gone(KeyRepos), "a list isn't a change to the repo agents work in")
		assert.Empty(t, r.Pending)
		run := r.Running
		assert.True(t, run.PassesGitHubWords("owner/open", "bea", "NONE"))
		assert.False(t, run.PassesGitHubWords("owner/open", "outsider", "NONE"))
		assert.True(t, run.PassesGitHubWords("owner/app", "carl", "NONE"))
		assert.False(t, run.PassesGitHubWords("owner/app", "bea", "OWNER"))
		assert.False(t, c.PassesGitHubWords("owner/app", "carl", "NONE"), "the config reloaded from is unchanged")
		assert.Equal(t, FromFile, settingOf(t, run, KeyGitHubCommentAuthors).Source)
	}
}

func settingOf(t *testing.T, c *Config, key string) Setting {
	t.Helper()
	for _, s := range c.Effective() {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("no setting %s", key)
	return Setting{}
}
