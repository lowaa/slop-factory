package doctor

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

var minGit = versions.Git.Min

func parseVersion(out string) (string, bool) { return versions.Parse(out) }

func compareVersions(a, b string) int { return versions.Compare(a, b) }
