package session

import (
	"fmt"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-review/internal/review"
)

const claudeToolNotes = `
How to work in this session:
- The repository under review is at %[1]s. Every path in this review is relative to it, but your working directory is elsewhere: give the Read, Grep and Glob tools absolute paths under it, and start shell commands with "cd %[1]s &&".
- The tools named above (get_diff, read_file, list_dir, grep, git_show, git_log, git_blame) are not available here. Use Read, Grep, Glob and your read-only, offline shell instead: "get_diff <path>" is "git diff <the Diffed against ref> -- <path>", which includes uncommitted edits; the others are the obvious git and file commands.
- There is no record_finding or submit_review. Your final answer is the review itself, in the JSON shape you have been given: "verdict", "summary" and every finding in "findings".
`

var claudeReviewSchema = mustMarshalSchema(review.SubmitReviewTool.Parameters)

// ClaudeVendor is Claude Code.
type ClaudeVendor struct{}

func (ClaudeVendor) Name() string    { return "claude" }
func (ClaudeVendor) Product() string { return "Claude Code" }
func (ClaudeVendor) Schema() []byte  { return claudeReviewSchema }

func (ClaudeVendor) ToolNotes(repoRoot string) string {
	return fmt.Sprintf(claudeToolNotes, repoRoot)
}

// RanModel is a substring match, so an alias ("opus") matches the model it
// resolved to.
func (ClaudeVendor) RanModel(reported []string, want string) bool {
	return slices.ContainsFunc(reported, func(m string) bool { return strings.Contains(m, want) })
}
