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
}

const permissionsFile = "briefing-permissions.json"

func permissionsOf(d *Data) *Permissions {
	return &Permissions{AutoMerge: d.Ticket.AutoMerge, Autonomy: d.Autonomy,
		Worktrees: slices.Clone(d.Worktrees), Repos: slices.Clone(d.Repos)}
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
		if now.AutoMerge {
			lines = append(lines, fmt.Sprintf("Ticket %s has **AutoMerge**: once your checks pass, merge it yourself, the way the user's briefing says.", ticket))
		} else {
			lines = append(lines, fmt.Sprintf("Ticket %s does **not** have AutoMerge: when the work is ready to merge, run `%s ready-to-merge` and end your turn; "+
				"merge only when the user tells you to.", ticket, cli))
		}
	}
	if was == nil || was.Autonomy != now.Autonomy {
		if now.Autonomy {
			lines = append(lines, "Autonomy is **on**: tickets you file are picked up by agents straight away, except audit paydowns which wait for user assignment.")
		} else {
			lines = append(lines, "Autonomy is **off**: tickets you file wait for the user to accept them.")
		}
	}
	if was == nil || !slices.Equal(was.Worktrees, now.Worktrees) {
		if len(now.Worktrees) == 0 {
			lines = append(lines, "You have no worktrees.")
		} else {
			l := "Your worktrees are now (work only in these, never in the main checkouts):"
			for _, w := range now.Worktrees {
				l += fmt.Sprintf("\n  - %s: `%s` (branch `%s`)", w.Repo, w.Path, w.Branch)
			}
			lines = append(lines, l)
		}
	}
	if was == nil || !slices.Equal(was.Repos, now.Repos) {
		names := make([]string, len(now.Repos))
		for i, r := range now.Repos {
			names[i] = fmt.Sprintf("**%s**: `%s`", r.Name, r.Path)
		}
		lines = append(lines, "The repos on this machine (the repo lookup) are now: "+strings.Join(names, ", ")+".")
	}
	if len(lines) == 0 {
		return ""
	}
	return "Since your briefing was written, what it says about these has changed. Go by this, not the briefing:\n\n- " +
		strings.Join(lines, "\n- ")
}
