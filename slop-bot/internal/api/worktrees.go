package api

// Worktree statuses in ListWorktrees.
const (
	// WorktreeInUse is a live agent's: it is cleaned up when the ticket ends.
	WorktreeInUse = "in_use"
	// WorktreeKept is an ended agent's that holds work Cleanup won't lose.
	WorktreeKept = "kept"
	// WorktreeReleased was handed to a person (`attach --no-resume`), and is
	// left alone for them.
	WorktreeReleased = "released"
	// WorktreeRemovable is an ended agent's that holds nothing a clean would
	// lose.
	WorktreeRemovable = "removable"
	// WorktreeUnchecked couldn't be checked; Error says why.
	WorktreeUnchecked = "unchecked"
)

// WorktreeReason is one thing removing a worktree would lose.
type WorktreeReason struct {
	// Kind is uncommitted, untracked, unpushed, locked, nested or
	// in_progress.
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// WorktreeLanding is work in a worktree that is on no remote, yet isn't lost
// with it: it landed on the default branch squashed or rebased.
type WorktreeLanding struct {
	// Commit is its tip, the way back to it once its branch is deleted.
	Commit string `json:"commit"`
	Detail string `json:"detail"`
}

// Worktree is one recorded worktree in ListWorktrees.
type Worktree struct {
	Ticket     string            `json:"ticket"`
	Agent      string            `json:"agent"`
	AgentState string            `json:"agent_state"`
	Repo       string            `json:"repo"`
	Path       string            `json:"path"`
	Branch     string            `json:"branch,omitempty"`
	Status     string            `json:"status"`
	Reasons    []WorktreeReason  `json:"reasons,omitempty"`
	Landed     []WorktreeLanding `json:"landed,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// CleanWorktrees is a CleanWorktrees request.
type CleanWorktrees struct {
	// Force discards what the worktrees hold: the CLI confirms it first.
	Force bool `json:"force,omitempty"`
}

// CleanedWorktree is what a clean did with one worktree.
type CleanedWorktree struct {
	Repo    string            `json:"repo"`
	Path    string            `json:"path"`
	Removed bool              `json:"removed"`
	Reasons []WorktreeReason  `json:"reasons,omitempty"`
	Landed  []WorktreeLanding `json:"landed,omitempty"`
	Error   string            `json:"error,omitempty"`
}
