package codexcli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-review/internal/clirun"
)

func argsFor(opts *Options) []string {
	return newCLI(opts).args(&clirun.Request{RepoRoot: "/repo"}, "/s.json", "/o.json")
}

func filesystemFlag(argv []string) (string, bool) {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "-c" && strings.HasPrefix(argv[i+1], "permissions.slop-review.filesystem=") {
			return argv[i+1], true
		}
	}
	return "", false
}

func TestArgs_StrictByDefault(t *testing.T) {
	argv := argsFor(&Options{})

	_, ok := filesystemFlag(argv)
	assert.False(t, ok, "without checks nothing is writable")
	assert.True(t, containsPair(argv, "-c", `permissions.slop-review.network.enabled=false`))
}

func TestArgs_RunChecksAddsWritableRootsAndScratchTempDirButKeepsNetworkOff(t *testing.T) {
	argv := argsFor(&Options{Checks: &clirun.Checks{WritableRoots: []string{"/cache/go-build", `/we"ird\dir`}, TempDir: "/scratch"}})

	fs, ok := filesystemFlag(argv)
	require.True(t, ok)
	assert.Equal(t, `permissions.slop-review.filesystem={"/cache/go-build"="write","/we\"ird\\dir"="write","/scratch"="write"}`, fs)
	assert.NotContains(t, fs, "tmpdir", "the system temp dir may contain the repository")
	assert.True(t, containsPair(argv, "-c", `permissions.slop-review.extends=":read-only"`))
	assert.True(t, containsPair(argv, "-c", `permissions.slop-review.network.enabled=false`))
	assert.True(t, containsPair(argv, "-c", `default_permissions="slop-review"`))
}

func TestArgs_RunChecksSkipsRootsThatCannotBeQuoted(t *testing.T) {
	argv := argsFor(&Options{Checks: &clirun.Checks{WritableRoots: []string{"/bad\ndir"}, TempDir: "/scratch"}})

	fs, ok := filesystemFlag(argv)
	require.True(t, ok)
	assert.Equal(t, `permissions.slop-review.filesystem={"/scratch"="write"}`, fs)
}
