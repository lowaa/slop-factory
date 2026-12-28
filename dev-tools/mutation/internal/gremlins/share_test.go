package gremlins

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseShare(t *testing.T) {
	t.Parallel()
	sh, err := ParseShare("2/5")
	require.NoError(t, err)
	assert.Equal(t, Share{Index: 2, Of: 5}, sh)
	for _, bad := range []string{"", "1", "0/2", "3/2", "-1/2", "1/2x", "01/2", "a/b"} {
		_, err := ParseShare(bad)
		require.ErrorContains(t, err, "want I/N", bad)
	}
}

// pkgDir is a package whose files have the given number of && in them.
func pkgDir(t *testing.T, files map[string]int) string {
	t.Helper()
	dir := t.TempDir()
	for name, n := range files {
		src := "package p\n\nvar _ = true" + strings.Repeat(" && true", n) + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600))
	}
	return dir
}

func TestEveryFileIsInExactlyOneShare(t *testing.T) {
	t.Parallel()
	files := map[string]int{"a.go": 9, "b.go": 5, "c.go": 4, "d.go": 0, "axgo.go": 1, "e_linux.go": 3}
	dir := pkgDir(t, files)
	for _, n := range []int{1, 2, 3, 8} {
		measured := map[string]int{}
		for i := 1; i <= n; i++ {
			pattern, err := Share{Index: i, Of: n}.Excludes(dir)
			require.NoError(t, err)
			for name := range files {
				if pattern == "" || !regexp.MustCompile(pattern).MatchString(name) {
					measured[name]++
				}
			}
		}
		for name := range files {
			assert.Equal(t, 1, measured[name], "%s in %d shares", name, n)
		}
	}
}

func TestAShareIsEvenByOperatorsAndLeavesTestsOut(t *testing.T) {
	t.Parallel()
	dir := pkgDir(t, map[string]int{"a.go": 9, "b.go": 5, "c.go": 4, "c_test.go": 50})
	first, err := Share{Index: 1, Of: 2}.Excludes(dir)
	require.NoError(t, err)
	second, err := Share{Index: 2, Of: 2}.Excludes(dir)
	require.NoError(t, err)
	assert.Equal(t, `^(b\.go|c\.go)$`, first)
	assert.Equal(t, `^(a\.go)$`, second)
}

func TestOneShareExcludesNothing(t *testing.T) {
	t.Parallel()
	pattern, err := Share{Index: 1, Of: 1}.Excludes(pkgDir(t, map[string]int{"a.go": 1}))
	require.NoError(t, err)
	assert.Empty(t, pattern)
}

func TestOperatorsCountsEachMutantOfAToken(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 4, operators([]byte("package p\n\nfunc f(a *int) { *a += 1; *a |= 2 }\n")))
	assert.Equal(t, 5, operators([]byte("package p\n\nfunc f(a, b int) bool { a++; return a < b && a == b } // <\n")))
}

func TestJoinPutsTheSharesTogether(t *testing.T) {
	t.Parallel()
	a := &Report{Files: []File{{Name: "a.go", Mutations: []Mutation{{Status: Killed}}}}}
	b := &Report{Files: []File{{Name: "b.go", Mutations: []Mutation{{Status: Lived}}}}}
	rep, err := Join([]*Report{a, b})
	require.NoError(t, err)
	assert.Equal(t, Counts{Killed: 1, Lived: 1}, rep.Counts())

	_, err = Join([]*Report{a, b, a})
	require.EqualError(t, err, "a.go is in more than one share")
}

// Gremlins lists mutants as they finish, and two can be at one position.
func TestSurvivorsAreInTheSameOrderHoweverTheyFinished(t *testing.T) {
	t.Parallel()
	boundary := Mutation{Type: "CONDITIONALS_BOUNDARY", Status: Lived, Line: 6, Column: 7}
	negation := Mutation{Type: "CONDITIONALS_NEGATION", Status: Lived, Line: 6, Column: 7}
	one := &Report{Files: []File{{Name: "a.go", Mutations: []Mutation{boundary, negation}}}}
	other := &Report{Files: []File{{Name: "a.go", Mutations: []Mutation{negation, boundary}}}}
	assert.Equal(t, one.Survivors(), other.Survivors())
}
