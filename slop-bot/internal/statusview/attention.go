package statusview

import (
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// attentionShown is how many items of a kind the text lists: `status` is
// read at a glance, and `-o json` has them all.
const attentionShown = 5

// attentionLine bounds an item's line, so one long question can't wrap
// the section.
const attentionLine = 100

// attentionKinds are the kinds in the order shown, each with its heading
// and the command that acts on it.
var attentionKinds = []struct{ kind, one, many, command string }{
	{"question", "question", "questions", "`slop-bot asks`; `slop-bot tell <agent> ...` answers"},
	{"permission", "permission ask", "permission asks", "`slop-bot asks`; `slop-bot allow <id>` or `slop-bot deny <id>`"},
	{"discussion", "discussion", "discussions", "`slop-bot discussions`"},
	{"merge", "merge waiting for you", "merges waiting for you", "`slop-bot tell <agent> merge`"},
	{"stalled", "stalled agent", "stalled agents", "`slop-bot tell <agent> ...` steers it"},
	{"unassigned", "agent-filed ticket waiting for you", "agent-filed tickets waiting for you",
		"`slop-bot ticket assign <id>` starts it, `slop-bot ticket cancel <id>` drops it"},
	{"doctor", "failing check", "failing checks", "`slop-bot doctor` says how to fix it"},
	{"message", "unread message", "unread messages", "`slop-bot inbox`"},
}

// Attention is the "Needs attention" section: one line when there is
// nothing, otherwise each kind's count and command and its first items.
func Attention(a *api.Attention) string {
	if a.Count == 0 {
		return "Needs attention: nothing\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Needs attention: %d\n", a.Count)
	for _, k := range attentionKinds {
		var items []*api.AttentionItem
		n := 0
		for i := range a.Items {
			if it := &a.Items[i]; it.Kind == k.kind {
				items = append(items, it)
				n += it.Count
			}
		}
		if n == 0 {
			continue
		}
		heading := k.many
		if n == 1 {
			heading = k.one
		}
		fmt.Fprintf(&b, "  %d %s: %s\n", n, heading, k.command)
		for _, it := range items[:min(len(items), attentionShown)] {
			fmt.Fprintf(&b, "    %s\n", attentionItem(it))
		}
		if more := len(items) - attentionShown; more > 0 {
			fmt.Fprintf(&b, "    and %d more\n", more)
		}
	}
	return b.String()
}

func attentionItem(it *api.AttentionItem) string {
	var who []string
	if it.Ask != 0 {
		who = append(who, fmt.Sprintf("#%d", it.Ask))
	}
	if it.Agent != "" {
		who = append(who, it.Agent)
	}
	if it.Ticket != "" {
		who = append(who, "ticket "+it.Ticket)
	}
	if it.Check != "" {
		who = append(who, it.Check)
	}
	if len(who) == 0 {
		who = append(who, "slop-bot")
	}
	s := strings.Join(who, " ")
	if it.Count > 1 {
		s += fmt.Sprintf(" (%d times)", it.Count)
	}
	text, _, _ := strings.Cut(it.Text, "\n")
	if r := []rune(text); len(r) > attentionLine {
		text = string(r[:attentionLine-1]) + "…"
	}
	return s + ": " + text
}
