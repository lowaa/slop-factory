package harnesstest

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agy"
	_ "github.com/lowaa/slop-factory/slop-bot/internal/harness/builtin"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/pi"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

const (
	pinsFile    = "../../tier2/harness_versions.env"
	protocolGen = "../harness/codex/protocol/protocol_gen.go"
)

// pinOf names each harness's version pin in pinsFile.
var pinOf = map[string]string{
	claudecode.Name: "CLAUDE_CODE_VERSION",
	codex.Name:      "CODEX_VERSION",
	pi.Name:         "PI_VERSION",
	agy.Name:        "AGY_VERSION",
}

// readPins reads pinsFile's KEY=VALUE lines. tier2.sh sources it, so
// anything fancier (quoting, expansion) would need this to grow with it.
func readPins(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(pinsFile)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	pins := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		require.True(t, ok, "%s: %q is not KEY=VALUE", pinsFile, line)
		pins[k] = v
	}
	require.NoError(t, sc.Err())
	return pins
}

// Tier 2 runs each harness at its pin, while doctor and the drivers warn
// outside the descriptor's Tested range: a pin bumped alone would pass tier
// 2 and still warn users on exactly the tested version.
func TestEachPinIsInsideItsHarnesssTestedRange(t *testing.T) {
	t.Parallel()
	pins := readPins(t)
	all := registry.Builtin.All()
	require.NotEmpty(t, all)
	for _, d := range all {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			key, ok := pinOf[d.Name]
			require.True(t, ok, "harness %s has no pin in %s; add it there and to pinOf", d.Name, pinsFile)
			pin := pins[key]
			require.NotEmpty(t, pin, "%s has no %s", pinsFile, key)
			assert.True(t, d.Tested.Contains(pin), "%s=%s is outside %s's Tested range (%s)", key, pin, d.Name, d.Tested)
		})
	}
}

// A *_VERSION pin naming no harness would be one tier 2 installs that this
// test never checks.
func TestEveryVersionPinNamesAHarness(t *testing.T) {
	t.Parallel()
	known := map[string]bool{}
	for name, key := range pinOf {
		_, ok := registry.Builtin.Lookup(name)
		assert.True(t, ok, "pinOf names %s, which isn't a builtin harness", name)
		known[key] = true
	}
	for key := range readPins(t) {
		if strings.HasSuffix(key, "_VERSION") {
			assert.True(t, known[key], "%s pins %s, which pinOf doesn't map to a harness", pinsFile, key)
		}
	}
}

var protocolVersionRE = regexp.MustCompile(`(?m)^// Schema of codex-cli (\S+)\.$`)

// The codex protocol types are generated from the pinned Codex's schema: a
// pin bumped without `go generate` tests the new Codex against the old
// types.
func TestCodexProtocolIsGeneratedFromThePinnedCodex(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile(protocolGen)
	require.NoError(t, err)
	m := protocolVersionRE.FindSubmatch(src)
	require.NotNil(t, m, "%s has no \"Schema of codex-cli\" header", protocolGen)
	assert.Equal(t, readPins(t)[pinOf[codex.Name]], string(m[1]),
		"%s is generated from another codex than the pin: go generate ./internal/harness/codex/protocol", protocolGen)
}
