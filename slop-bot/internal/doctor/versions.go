package doctor

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// minGit is required, not merely tested: the worktree package reads `git
// worktree list --porcelain -z`, which arrived in 2.36.
const minGit = "2.36"

func parseVersion(out string) (string, bool) { return versions.Parse(out) }

func compareVersions(a, b string) int { return versions.Compare(a, b) }
