package clirun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExposesRepo(t *testing.T) {
	parent, other := t.TempDir(), t.TempDir()
	repo := filepath.Join(parent, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "sub"), 0o755))
	require.NoError(t, os.Symlink(repo, filepath.Join(other, "link")))
	t.Chdir(repo)

	for name, tc := range map[string]struct {
		dir  string
		want bool
	}{
		"the filesystem root":                 {"/", true},
		"the repo":                            {repo, true},
		"its parent":                          {parent, true},
		"inside it":                           {filepath.Join(repo, "sub"), true},
		"not there yet, inside it":            {filepath.Join(repo, "new", "cache"), true},
		"a link to it":                        {filepath.Join(other, "link"), true},
		"not there yet, through a link to it": {filepath.Join(other, "link", "new", "cache"), true},
		"relative, inside it":                 {"cache", true},
		"up and back":                         {filepath.Join(repo, "x", ".."), true},
		"unrelated":                           {other, false},
		"not there yet, unrelated":            {filepath.Join(other, "new", "cache"), false},
		"a sibling whose name starts alike":   {repo + "-2", false},
		"a sibling whose name starts with ..": {filepath.Join(parent, "..repo"), false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, ExposesRepo(tc.dir, repo))
		})
	}
	assert.True(t, ExposesRepo(repo, filepath.Join(other, "link")), "the repo may be named through a link too")
}

func TestTail(t *testing.T) {
	assert.Equal(t, "abc", Tail("abc", 3))
	assert.Equal(t, "...bc", Tail("abc", 2))
}
