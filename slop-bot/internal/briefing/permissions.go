package briefing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Permissions is what an agent's briefing told it it may do and where it
// works. A resumed agent keeps the briefing it started with (Ensure), so
// slop-bot keeps this record beside it, of what the agent was last told,
// and tells it what has changed since.
type Permissions struct {
	AutoMerge bool       `json:"auto_merge"`
	Autonomy  bool       `json:"autonomy"`
	Worktrees []Worktree `json:"worktrees"`
	Repos     []Repo     `json:"repos"`
	// Issue is Ticket.Issue.
	Issue string `json:"issue,omitempty"`
	// ParentIssue is Ticket.ParentIssue.
	ParentIssue string `json:"parent_issue,omitempty"`
}

const permissionsFile = "briefing-permissions.json"

// Notice is what an agent kept on its old briefing must hear of its
// permissions.
type Notice struct {
	Text string
	dir  string
	now  *Permissions
}

// Told records the notice as given, once its message is on its way: a
// resume that fails before then tells it again.
func (n *Notice) Told() error { return writePermissions(n.dir, n.now) }

func permissionsOf(d *Data) *Permissions {
	return &Permissions{AutoMerge: d.Ticket.AutoMerge, Autonomy: d.Autonomy,
		Worktrees: slices.Clone(d.Worktrees), Repos: slices.Clone(d.Repos),
		Issue: d.Ticket.Issue, ParentIssue: d.Ticket.ParentIssue}
}

// permissionsToRecord is permissionsOf, keeping the parent issue already on
// record when d couldn't say what it is: an unreadable parent is not an
// unshared one.
func permissionsToRecord(dir string, d *Data) *Permissions {
	p := permissionsOf(d)
	if !d.ParentIssueUnreadable {
		return p
	}
	if was, err := readPermissions(dir); err == nil && was != nil {
		p.ParentIssue = was.ParentIssue
	}
	return p
}

func writePermissions(dir string, p *Permissions) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, permissionsFile), b, 0o600)
}

// readPermissions is the record in dir; nil when there is none, as for a
// briefing frozen before slop-bot kept one.
func readPermissions(dir string) (*Permissions, error) {
	b, err := os.ReadFile(filepath.Join(dir, permissionsFile)) // #nosec G304 -- dir is slop-bot's own state
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Permissions
	if err := json.Unmarshal(b, &p); err != nil {
		// A record that can't be read says nothing: the agent is told
		// everything again.
		return nil, nil //nolint:nilerr // see above
	}
	return &p, nil
}

// changeNotice is what an agent told was before must hear now is; "" when
// nothing changed. With no record of what it was told, it hears it all.
func changeNotice(was, now *Permissions, ticket, cli string) string {
	var lines []string
	if was == nil || was.AutoMerge != now.AutoMerge {
		lines = append(lines, autoMergeLine(now.AutoMerge, ticket, cli))
	}
	if was == nil || was.Autonomy != now.Autonomy {
		lines = append(lines, autonomyLine(now.Autonomy))
	}
	if was == nil || !slices.Equal(was.Worktrees, now.Worktrees) {
		lines = append(lines, worktreesLine(now.Worktrees))
	}
	if was == nil || !slices.Equal(was.Repos, now.Repos) {
		lines = append(lines, reposLine(now.Repos))
	}
	if line := issueChange(was, now); line != "" {
		lines = append(lines, line)
	}
	if line := parentIssueChange(was, now); line != "" {
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	return "Since your briefing was written, what it says about these has changed. Go by this, not the briefing:\n\n- " +
		strings.Join(lines, "\n- ")
}

// issueChange is changeNotice's line on the issue the ticket is shared as.
func issueChange(was, now *Permissions) string {
	before := ""
	if was != nil {
		before = was.Issue
	}
	switch {
	case before == now.Issue:
		return ""
	case now.Issue == "":
		return "The ticket is no longer shared as GitHub issue " + before + ": don't mention the issue in a pull request."
	}
	return IssueLine(now.Issue)
}

// parentIssueChange is changeNotice's line on the parent ticket's issue.
func parentIssueChange(was, now *Permissions) string {
	before := ""
	if was != nil {
		before = was.ParentIssue
	}
	switch {
	case before == now.ParentIssue:
		return ""
	case now.ParentIssue == "":
		return "The parent ticket is no longer shared as GitHub issue " + before + ": don't mention the parent issue in a pull request."
	}
	return ParentLine(now.ParentIssue)
}

func autoMergeLine(on bool, ticket, cli string) string {
	if on {
		return fmt.Sprintf("Ticket %s has **AutoMerge**: once your checks pass, merge it yourself, the way the user's briefing says.", ticket)
	}
	return fmt.Sprintf("Ticket %s does **not** have AutoMerge: when the work is ready to merge, run `%s ready-to-merge` and end your turn; "+
		"merge only when the user tells you to.", ticket, cli)
}

func autonomyLine(on bool) string {
	if on {
		return "Autonomy is **on**: tickets you file are picked up by agents straight away, except audit paydowns which wait for user assignment."
	}
	return "Autonomy is **off**: tickets you file wait for the user to accept them."
}

func worktreesLine(worktrees []Worktree) string {
	if len(worktrees) == 0 {
		return "You have no worktrees."
	}
	l := "Your worktrees are now (work only in these, never in the main checkouts):"
	for _, w := range worktrees {
		l += fmt.Sprintf("\n  - %s: `%s` (branch `%s`)", w.Repo, w.Path, w.Branch)
	}
	return l
}

func reposLine(repos []Repo) string {
	names := make([]string, len(repos))
	for i, r := range repos {
		names[i] = fmt.Sprintf("**%s**: `%s`", r.Name, r.Path)
	}
	return "The repos on this machine (the repo lookup) are now: " + strings.Join(names, ", ") + "."
}
