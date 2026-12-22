package statusview

import (
	"fmt"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/textfmt"
)

// Host is a cordoned or drained host on one line: its state, since when,
// what that means now, and the command that undoes it. It is "" for a host
// in service.
func Host(h *api.Host, now time.Time) string {
	if h == nil || h.State == api.HostInService {
		return ""
	}
	return fmt.Sprintf("%s since %s: %s (slop-bot uncordon)", h.State, clockTime(h.Since, now), hostMeans(h, now))
}

func hostMeans(h *api.Host, now time.Time) string {
	switch h.State {
	case api.HostCordoned:
		return "no new tickets start"
	case api.HostDrained:
		return "safe to switch off"
	case api.HostDraining:
		s := fmt.Sprintf("%d of %d agents still %s", len(h.Left), h.Agents, stillDoing(h.Left))
		if len(h.Left) == 0 {
			s = "about to be drained"
		}
		if !h.Deadline.IsZero() {
			s += ", turns cut short at " + clockTime(h.Deadline, now)
		}
		return s
	}
	return "this CLI doesn't know that state"
}

// doingText is what a drain waits for an agent to end, in the order shown.
var doingText = []struct{ doing, text string }{
	{api.DoingTurn, "in a turn"},
	{api.DoingStart, "starting"},
	{api.DoingAttached, "attached to a person"},
	{api.DoingPersonIn, "with a person in the session"},
	{api.DoingEnd, "ending"},
	{api.DoingPause, "pausing"},
}

func stillDoing(left []api.HostAgent) string {
	count := map[string]int{}
	for _, a := range left {
		count[a.Doing]++
	}
	var parts []string
	for _, d := range doingText {
		n := count[d.doing]
		if n > 0 && n == len(left) {
			return d.text
		}
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, d.text))
		}
	}
	return "running: " + strings.Join(parts, ", ")
}

// HostAgent is an agent a drain waits for on one line: who, what it is
// doing and for how long, and what ends that when it is up to a person.
func HostAgent(a *api.HostAgent, now time.Time) string {
	who := "agent " + a.Agent + " (ticket " + a.Ticket + ")"
	if a.Agent == "" {
		who = "ticket " + a.Ticket
	}
	what := a.Doing
	for _, d := range doingText {
		if d.doing == a.Doing {
			what = d.text
		}
	}
	switch a.Doing {
	case api.DoingTurn:
		if !a.Since.IsZero() {
			what += " for " + textfmt.Duration(now.Sub(a.Since))
		}
	case api.DoingAttached:
		what += ": it waits for the hand-back (`slop-bot detach " + a.Agent + "`)"
	case api.DoingPersonIn:
		what += ": it waits for them to leave"
	}
	return who + ": " + what
}

// clockTime is t as a person reads it: the time alone, for today.
func clockTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2 15:04")
}

// TicketsAway says on one line that the tickets can't be read, since when
// and what that means; "" when they can.
func TicketsAway(st *api.Status, now time.Time) string {
	if st.TicketFeed == nil {
		return ""
	}
	why, _, _ := strings.Cut(st.TicketFeed.Error, "\n")
	return fmt.Sprintf("tickets unreachable since %s: agents carry on, no new tickets start (%s)", clockTime(st.TicketFeed.Since, now), why)
}
