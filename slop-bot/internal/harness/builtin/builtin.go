// Package builtin registers this build's harnesses in registry.Builtin.
// Import it, for its effect, from whatever reads the registry: the CLI does,
// and so does a test that loads a config naming a harness.
package builtin

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agy"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/claudecode"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/codex"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/pi"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// The order is the one the config template and messages list them in, and
// the first is the default harness. It is set here rather than by each
// package's own init, whose order Go fixes by import path.
func init() {
	for _, d := range []*registry.Descriptor{claudecode.Descriptor, codex.Descriptor, pi.Descriptor, agy.Descriptor} {
		registry.Builtin.Register(d)
	}
}
