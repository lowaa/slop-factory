// Package speakable decides what of a reply may be said aloud, and what must
// be. It hides credentials, leaves code, tables and logs on the screen, finds
// the sentences that have to be heard, and holds a summary to all of that. It
// goes by rules alone, so it holds whatever a model does.
package speakable

import (
	"regexp"
	"slices"
	"strings"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// maxNotices is how many sentences are added to a summary that lacks them.
const maxNotices = 6

// Document is a reply made ready to be summarised.
type Document struct {
	// Prose is what can be said, a paragraph a line, without credentials.
	Prose content.Text
	// Code is what was left on screen, without credentials.
	Code content.Text
	// OnScreen reports that something was left on screen.
	OnScreen bool

	notices []Notice
}

// Parse reads a reply as an agent wrote it.
func Parse(reply content.Text) *Document {
	p := read(hide(strings.ToValidUTF8(reply.Reveal(), "")))
	said := make([]string, 0, len(p.paragraphs))
	for _, para := range p.paragraphs {
		p.unsaid = append(p.unsaid, inQuotation(para)...)
		if s := plain(para); s != "" {
			said = append(said, s)
		}
	}
	d := &Document{
		Prose: content.NewText(strings.Join(said, "\n")), Code: content.NewText(strings.Join(p.code, "\n\n")),
		OnScreen: p.onScreen, notices: notices(said),
	}
	d.addUnsaid(p.unsaid)
	return d
}

// addUnsaid adds what only a table, a log or a quote shows. When the prose
// has a notice of that class too, that is the better account of it.
func (d *Document) addUnsaid(unsaid []Notice) {
	for _, u := range unsaid {
		if !slices.ContainsFunc(d.notices, func(n Notice) bool { return n.Class == u.Class }) {
			d.notices = append(d.notices, u)
		}
	}
}

// Class is the most urgent thing in the document, or otherwise.
func (d *Document) Class(otherwise Class) Class { return most(d.notices, otherwise) }

// Urgent reports whether something in the document must be heard.
func (d *Document) Urgent() bool { return len(d.notices) > 0 }

// Notices is what must be heard, in its own words.
func (d *Document) Notices() content.Text { return content.NewText(spoken(d.notices)) }

// spoken puts notices in order, with what waits for an answer last.
func spoken(ns []Notice) string {
	ns = slices.Clone(ns)
	extra := 0
	if len(ns) > maxNotices {
		// The most urgent stay, in the order they were written.
		ranked := slices.Clone(ns)
		slices.SortStableFunc(ranked, func(a, b Notice) int { return urgency[b.Class] - urgency[a.Class] })
		keep := ranked[:maxNotices]
		extra = len(ns) - maxNotices
		ns = slices.DeleteFunc(ns, func(n Notice) bool { return !slices.Contains(keep, n) })
	}
	slices.SortStableFunc(ns, func(a, b Notice) int { return waits(a) - waits(b) })
	out := make([]string, 0, len(ns)+1)
	for _, n := range ns {
		out = append(out, n.Text)
	}
	if extra > 0 {
		out = append(out, "There are more warnings or failures on screen.")
	}
	return strings.Join(out, " ")
}

func waits(n Notice) int {
	if n.Class == Decision {
		return 1
	}
	return 0
}

var thinking = regexp.MustCompile(`(?s)^.*</think>|<think>.*$`)

// Clean is words with everything taken out that mustn't be said, whoever
// wrote them.
func Clean(words content.Text) content.Text {
	p := read(hide(thinking.ReplaceAllString(strings.ToValidUTF8(words.Reveal(), ""), "")))
	out := make([]string, 0, len(p.paragraphs))
	for _, para := range p.paragraphs {
		if s := plain(para); s != "" {
			out = append(out, finish(s))
		}
	}
	return content.NewText(strings.Join(out, " "))
}

// Limit cuts words to whole sentences, or to max characters if the first
// is longer than that.
func Limit(words content.Text, maximum int) content.Text {
	s := words.Reveal()
	if len(s) <= maximum {
		return words
	}
	var kept string
	for _, next := range sentences(s) {
		if len(kept)+1+len(next) > maximum {
			break
		}
		kept = strings.TrimSpace(kept + " " + next)
	}
	if kept == "" {
		kept = strings.ToValidUTF8(s[:maximum], "")
		if i := strings.LastIndexByte(kept, ' '); i > 0 {
			kept = kept[:i]
		}
		kept = finish(kept)
	}
	return content.NewText(kept)
}

// unasked is words without the questions that the document doesn't ask: a
// listener would answer them, and the agent would get an answer to nothing.
func (d *Document) unasked(words content.Text) content.Text {
	asks := slices.ContainsFunc(d.notices, func(n Notice) bool { return n.Class == Decision && !n.described })
	all := slices.DeleteFunc(sentences(words.Reveal()), func(s string) bool {
		return classify(s) == Decision && !(asks && d.asked(s))
	})
	return content.NewText(strings.Join(all, " "))
}

// Refusal is the rule that a summary broke, or blank. It is a fixed set, and
// safe to log.
type Refusal string

const (
	// NothingLeft is a summary of nothing but what mustn't be said, such as a
	// question of its own.
	NothingLeft Refusal = "nothing_left"
	// Invented is one that claims what the document doesn't.
	Invented Refusal = "invented"
	// GoodNewsAlone is one that hides that something failed.
	GoodNewsAlone Refusal = "good_news_alone"
)

// Hold makes a model's summary of the document fit to say: cleaned, at most
// maximum characters, and followed by whatever must be heard and isn't in
// it. If the summary breaks a rule, the answer is blank and says which.
func (d *Document) Hold(summary content.Text, maximum int) (content.Text, Refusal) {
	said := Limit(d.unasked(Clean(summary)), maximum).Reveal()
	switch {
	case said == "":
		return content.Text{}, NothingLeft
	case d.invents(said):
		return content.Text{}, Invented
	}
	var missing []Notice
	for _, n := range d.notices {
		if covers(said, n) {
			continue
		}
		if n.Class == Failure && succeeds.MatchString(said) {
			return content.Text{}, GoodNewsAlone
		}
		missing = append(missing, n)
	}
	return content.NewText(strings.TrimSpace(said + " " + spoken(missing))), ""
}
