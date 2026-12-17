// Package forges is the forges this build knows. It is the one place that
// names them, so config and the daemon don't keep lists of their own.
package forges

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/github"
)

// Names are the forges a repo's config may name, besides forge.None.
func Names() []string { return []string{github.Name} }

// New is this build's forges, running their CLIs through r.
func New(r execx.Runner) *forge.Set {
	return forge.NewSet(github.New(&github.Options{Runner: r}))
}
