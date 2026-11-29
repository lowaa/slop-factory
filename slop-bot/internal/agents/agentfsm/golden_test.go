package agentfsm

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden diagram and listing in testdata/")

// The diagram and the listing are checked in, generated, so a change to the
// definition shows in review as a change to them. `go test -run TestGolden
// -update` (or `go generate`) rewrites them.
//
//go:generate go test -run TestGolden -update .

const goldenAttributes = `# Written by TestGolden (golden_test.go): ` + "`go test -run TestGolden -update`" + `,
# or ` + "`go generate`" + `, from the definition's Mermaid() and Describe().
* linguist-generated=true
.gitattributes linguist-generated=false
`

func TestGolden(t *testing.T) {
	t.Parallel()
	def := mustDefinition(t)
	for file, got := range map[string]string{
		"agent.mmd": def.Mermaid(),
		"agent.txt": def.Describe(),
		// Kept with them, so review collapses them as generated.
		".gitattributes": goldenAttributes,
	} {
		path := filepath.Join("testdata", file)
		if *update {
			require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
			continue
		}
		want, err := os.ReadFile(path) // #nosec G304 -- a fixed test file
		require.NoError(t, err, "run `go test -run TestGolden -update` to write it")
		assert.Equal(t, string(want), got, "%s is stale: run `go test -run TestGolden -update`", path)
	}
}
