// Package versions reads and compares the versions of the tools slop-bot
// runs. Each harness's tested range is in its registry descriptor
// (Descriptor.Tested): doctor checks the installed binaries against them,
// and the drivers check the version a harness reports at its handshake.
package versions

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Range is a tested range: Min inclusive, Below exclusive. Below is the
// next minor release, because the harnesses ship patch releases daily and
// their protocols have changed at minor ones. The zero Range is untested:
// it contains everything.
type Range struct {
	Min   string
	Below string
}

// Tmux is tmux's tested range, for the tui driver. A harness's ranges
// start at the versions its spikes and tier-2 tests ran against
// (2026-11-28); widen one only after running its live and scripted tests on
// the new version.
var Tmux = Range{Min: "3.4"}

// Git is required, not merely tested: the worktree package reads `git
// worktree list --porcelain -z`, which arrived in 2.36.
var Git = Range{Min: "2.36"}

var versionRE = regexp.MustCompile(`\d+(\.\d+)+`)

// Parse finds the first dotted version in a version string, which each
// tool decorates differently ("git version 2.55.0", "codex-cli 0.172.0",
// "2.1.332 (Claude Code)", "tmux 3.4a").
func Parse(out string) (string, bool) {
	v := versionRE.FindString(out)
	return v, v != ""
}

// Compare compares dotted versions numerically, a missing part counting as
// 0.
func Compare(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		x, y := part(as, i), part(bs, i)
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func part(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(parts[i])
	return n
}

// Contains says v is in the range.
func (r Range) Contains(v string) bool {
	if r.Min != "" && Compare(v, r.Min) < 0 {
		return false
	}
	return r.Below == "" || Compare(v, r.Below) < 0
}

func (r Range) String() string {
	if r.Below == "" {
		return r.Min + " or later"
	}
	return fmt.Sprintf("%s up to %s", r.Min, r.Below)
}
