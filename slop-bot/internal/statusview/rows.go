package statusview

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// Columns are the agent table's headers. `status` and `tui` both show
// Rows under them, so the two can't disagree about an agent.
var Columns = []string{"TICKET", "AGENT", "TITLE", "STATUS", "STATE", "LAST", "HARNESS", "MODEL", "POOL", "BLOCKERS", "REVIEW", "NOTE"}

// flexible columns (TITLE and NOTE) absorb a narrow terminal first.
var flexible = map[int]bool{2: true, 11: true}

// Rows are st's agents as table cells, sorted by ticket, with times as of
// now.
func Rows(st *api.Status, now time.Time) [][]string {
	agents := append([]api.AgentStatus(nil), st.Agents...)
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].Ticket < agents[j].Ticket })
	rows := make([][]string, 0, len(agents))
	for i := range agents {
		a := &agents[i]
		rows = append(rows, []string{
			a.Ticket, a.ID, a.Title, textfmt.Dash(a.TicketStatus), stateCell(a, st.Limits, now), lastCell(a, now),
			a.Harness, modelEffort(a), a.Pool, textfmt.Dash(strings.Join(a.Blockers, ",")), reviewCell(a), textfmt.Dash(a.Note),
		})
	}
	return rows
}

// stateCell is the state, how long it has held, and the nudges it took to
// get there: an idle agent nudged twice is close to stalled.
func stateCell(a *api.AgentStatus, limits []api.HarnessLimit, now time.Time) string {
	// Neither its plan's reset nor a slot starts an agent on a drained host,
	// or one stopped as its ticket isn't the user's or is leaving.
	held := a.Drain != "" || a.NotAssigned || a.LeavingHost
	if a.State == "limit_wait" && !held {
		var until time.Time
		for _, l := range limits {
			if l.Harness == a.Harness && l.Held && l.LapsesAt.After(until) {
				until = l.LapsesAt
			}
		}
		if until.After(now) {
			return "plan limit until " + until.Local().Format("Jan 2 15:04")
		}
		return "plan reset, waiting for slot"
	}
	if cell := networkCell(a, now); cell != "" && !held {
		return cell
	}
	s := a.StateLabel() + " " + textfmt.Duration(now.Sub(a.Since))
	if a.Nudges > 0 {
		s += fmt.Sprintf(", nudged %d", a.Nudges)
	}
	return s
}

// networkCell is stateCell for an agent waiting for its harness's API, ""
// for any other. One in a turn is trying now: its harness is, by itself or
// because slop-bot tried the turn again.
func networkCell(a *api.AgentStatus, now time.Time) string {
	const waiting = "waiting for the network, "
	switch {
	case a.NetworkSince == nil:
		return ""
	case a.State == "refining" || a.State == "working":
		return waiting + "trying now"
	case a.NextTryAt == nil:
		return ""
	case a.NextTryAt.After(now):
		return waiting + "next try in " + textfmt.Duration(a.NextTryAt.Sub(now))
	}
	return waiting + "next try when a slot is free"
}

// lastCell is how long ago the agent last did anything in its
// conversation, and its last tool: a busy-looking agent silent for 40
// minutes reads "40m Bash".
func lastCell(a *api.AgentStatus, now time.Time) string {
	if a.LastEventAt == nil {
		return "-"
	}
	s := textfmt.Duration(now.Sub(*a.LastEventAt))
	if a.LastTool != "" {
		s += " " + a.LastTool
	}
	return s
}

// reviewCell is the ticket's reviews by number, the URL being too wide for
// the table (`status -o json` and `ticket show` have it): "#34", or
// "repo#34" each when the ticket has reviews in more than one repo.
func reviewCell(a *api.AgentStatus) string {
	cells := make([]string, 0, len(a.Reviews))
	for _, r := range a.Reviews {
		c := fmt.Sprintf("#%d", r.Number)
		if len(a.Reviews) > 1 {
			c = r.Repo + c
		}
		cells = append(cells, c)
	}
	return textfmt.Dash(strings.Join(cells, ","))
}

func modelEffort(a *api.AgentStatus) string {
	switch {
	case a.Model != "" && a.Effort != "":
		return a.Model + "/" + a.Effort
	case a.Model != "":
		return a.Model
	}
	return textfmt.Dash(a.Effort)
}

// Summary is the pools' use, autonomy and its budget, on one line.
func Summary(st *api.Status) string {
	var pools []string
	for _, p := range st.Pools {
		name := p.Pool
		if name == "normal" {
			name = "pool"
		}
		pools = append(pools, fmt.Sprintf("%s %d/%d", name, p.Active, p.Max))
	}
	if len(pools) == 0 {
		pools = []string{"pool n/a"}
	}
	autonomy := "autonomy off"
	if st.Autonomy {
		autonomy = "autonomy on"
	}
	return fmt.Sprintf("%s | %s, agent-filed %d/%d", strings.Join(pools, ", "), autonomy, st.Outstanding, st.Budget)
}

// Plan is the harnesses' plan windows on one line as of now, for the TUI's
// header. A window that has lapsed since its report shows its figure as the
// last one seen.
func Plan(st *api.Status, now time.Time) string {
	if len(st.Limits) == 0 {
		return "plan: n/a"
	}
	ls := make([]string, 0, len(st.Limits))
	for i := range st.Limits {
		ls = append(ls, planWindow(&st.Limits[i], now))
	}
	return "plan: " + strings.Join(ls, ", ")
}

func planWindow(l *api.HarnessLimit, now time.Time) string {
	name := l.Name()
	if l.Lapsed(now) {
		if l.ResetsAt.IsZero() {
			return fmt.Sprintf("%s no report for %s (last %.0f%%)", name, textfmt.Duration(now.Sub(l.ReportedAt)), l.UsedPercent)
		}
		return fmt.Sprintf("%s reset %s ago (last %.0f%%)", name, textfmt.Duration(now.Sub(l.ResetsAt)), l.UsedPercent)
	}
	s := fmt.Sprintf("%s %.0f%%", name, l.UsedPercent)
	if !l.ResetsAt.IsZero() {
		s += " resets in " + textfmt.Duration(l.ResetsAt.Sub(now))
	}
	if l.Held {
		s += " HELD"
	}
	return s
}
