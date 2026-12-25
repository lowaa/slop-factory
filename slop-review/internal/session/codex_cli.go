package session

import (
	"slices"

	"github.com/lowaa/slop-factory/slop-review/internal/codexcli"
	"github.com/lowaa/slop-factory/slop-review/internal/review"
)

const codexToolNotes = `
How to work in this session:
- The tools named above (get_diff, read_file, list_dir, grep, git_show, git_log, git_blame) are not available here. Use your own read-only shell instead: "get_diff <path>" is "git diff <the Diffed against ref> -- <path>", which includes uncommitted edits; the others are the obvious git and file commands.
- There is no record_finding or submit_review. Your final message is the review itself, in the JSON shape you have been given: "verdict", "summary" and every finding in "findings".
- Every finding needs every field. Use 0 for "line" when a finding is not about one line.
`

var codexReviewSchema = mustMarshalSchema(codexcli.StrictSchema(review.SubmitReviewTool.Parameters))

// CodexVendor is the Codex CLI.
type CodexVendor struct{}

func (CodexVendor) Name() string            { return "codex" }
func (CodexVendor) Product() string         { return "Codex" }
func (CodexVendor) Schema() []byte          { return codexReviewSchema }
func (CodexVendor) ToolNotes(string) string { return codexToolNotes }

func (CodexVendor) RanModel(reported []string, want string) bool {
	return slices.Contains(reported, want)
}
