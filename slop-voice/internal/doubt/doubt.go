// Package doubt finds what in a transcript to ask the user about before
// anyone acts on it: a command that is hard to undo, a ticket's number, or a
// bare yes, that may have been misheard.
package doubt

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// Reason is why to ask.
type Reason int

const (
	// Unclear means it wasn't heard clearly, or nobody can say how clearly.
	Unclear Reason = iota + 1
	// Corrected means that one number was given and then another.
	Corrected
	// Critical means that nothing seemed wrong, but a command that is hard to
	// undo names this number. An engine can hear 234 as 230 and be sure of it.
	Critical
	// Brief means that there was so little speech that the words may be made up,
	// or be others that sound alike.
	Brief
	// MadeUp means that they are what engines write when there was hardly any
	// speech, however much there seemed to be.
	MadeUp
)

// Doubt is one thing to ask about.
type Doubt struct {
	// Words are as in the transcript. For Brief and MadeUp they are all of it.
	Words  content.Text
	Reason Reason
}

// sure is the confidence a word needs. Asking once too often is cheaper than
// merging the wrong thing.
const sure = 0.8

// sureAnswer is that of a word alone that the page is waiting for, on the scale of a
// model that has one for such words. Whisper has none: 14 of 1015 words that sound like
// "send" are taken for it as it is, and more of them with a lower limit
// (TestAccuracyOfAnAnswer).
const sureAnswer = 0.6

var (
	// The forms are listed, as a stem would take in "closely" and "merger".
	commands = set(`merge merges merging merged delete deletes deleting deleted remove removes removing removed
		cancel cancels cancelling canceling cancelled canceled approve approves approving approved
		reject rejects rejecting rejected deploy deploys deploying deployed release releases releasing released
		publish publishes publishing published close closes closing closed revert reverts reverting reverted
		reset resets resetting discard discards discarding discarded drop drops dropping dropped
		push pushes pushing pushed abort aborts stop stops kill kills`)
	refers = set("ticket tickets issue issues pr prs pull request requests number numbers bug task epic")
	// between may stand between a word that refers and its number.
	between = set("number numbers request is the and or to")
	spelled = set(`zero oh one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen
		sixteen seventeen eighteen nineteen twenty thirty forty fifty sixty seventy eighty ninety hundred thousand`)
	corrects = set("no sorry wait actually rather oops correction mean meant scratch instead not")
	// What a yes is made of. On its own it may let something through.
	agrees = set("yes yeah yep yup correct right that's confirm confirmed ok okay sure send it go ahead do please")
	digits = regexp.MustCompile(`^#?\d[\d,.-]*$`)
)

// near is how many words may come between a number and its correction.
const near = 4

func set(words string) map[string]bool {
	s := map[string]bool{}
	for _, w := range strings.Fields(words) {
		s[w] = true
	}
	return s
}

type word struct {
	text, plain string
	confidence  float64
	comma       bool // after it
}

// Find is what to ask about said, in its order.
func Find(said *provider.Transcription) []Doubt {
	words := split(said)
	if said.Words != nil && agreement(words) {
		return []Doubt{{Words: content.NewText(join(words)), Reason: Unclear}}
	}
	commanded := slices.ContainsFunc(words, func(w word) bool { return commands[w.plain] })
	var found []Doubt
	for at := 0; at < len(words); {
		w := words[at]
		if commands[w.plain] {
			if w.confidence < sure {
				found = append(found, Doubt{Words: content.NewText(w.text), Reason: Unclear})
			}
			at++
			continue
		}
		end := number(words, at)
		if end == at {
			at++
			continue
		}
		if from, ok := corrected(words, at); ok {
			found = slices.DeleteFunc(found, func(d Doubt) bool { return d.Words.Reveal() == from })
			found = append(found, Doubt{Words: content.NewText(join(words[at:end])), Reason: Corrected})
		} else if many, ok := reference(words, at); ok {
			unclear := beside(words, at, end, many) || slices.ContainsFunc(words[at:end], func(w word) bool { return w.confidence < sure })
			switch {
			case unclear:
				found = append(found, Doubt{Words: content.NewText(join(words[at:end])), Reason: Unclear})
			case commanded:
				found = append(found, Doubt{Words: content.NewText(join(words[at:end])), Reason: Critical})
			}
		}
		at = end
	}
	return found
}

// Answers reports whether said is a word alone that is sure enough to be the answer that
// a page is waiting for, though Find says that it is unclear. Only the page knows whether
// it waits for that word.
func Answers(said *provider.Transcription) bool { return said.Alone >= sureAnswer }

// agreement reports whether words only say yes, and weren't heard clearly. An
// engine that never says how clearly would have every yes asked about.
func agreement(words []word) bool {
	return !slices.ContainsFunc(words, func(w word) bool { return !agrees[w.plain] }) &&
		slices.ContainsFunc(words, func(w word) bool { return w.confidence < sure })
}

// split is the transcript's words. Without confidences each has none.
func split(said *provider.Transcription) []word {
	var words []word
	one := func(text string, confidence float64) {
		plain := strings.TrimFunc(strings.ToLower(text), func(r rune) bool {
			return r != '#' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		if plain != "" {
			words = append(words, word{text: strings.TrimRightFunc(text, unicode.IsPunct), plain: plain, confidence: confidence, comma: strings.HasSuffix(text, ",")})
		}
	}
	// "4-no" is a number and its correction, whatever the engine writes.
	add := func(text string, confidence float64) {
		parts := strings.Split(text, "-")
		if !slices.ContainsFunc(parts, func(p string) bool {
			p = strings.ToLower(strings.TrimFunc(p, unicode.IsPunct))
			return commands[p] || corrects[p] || refers[p]
		}) {
			parts = []string{text}
		}
		for _, p := range parts {
			one(p, confidence)
		}
	}
	if said.Words == nil {
		for _, w := range strings.Fields(said.Text.Reveal()) {
			add(w, 0)
		}
		return words
	}
	for _, w := range said.Words {
		add(w.Text.Reveal(), w.Confidence)
	}
	return words
}

// number is where the number that starts at from ends, or from if there is
// none. Spoken words can make one up together.
func number(words []word, from int) int {
	if digits.MatchString(words[from].plain) {
		return from + 1
	}
	at := from
	for at < len(words) && isSpelled(words[at].plain) {
		at++
	}
	return at
}

func isSpelled(plain string) bool {
	for _, part := range strings.Split(plain, "-") {
		if !spelled[part] {
			return false
		}
	}
	return true
}

func isNumber(w word) bool { return digits.MatchString(w.plain) || isSpelled(w.plain) }

// beside reports whether another number is right next to this one, but for a
// list of many. "ticket 230. 4" is how an engine writes 234 when it is wrong,
// and sure of it.
func beside(words []word, from, end int, many bool) bool {
	return (from > 0 && isNumber(words[from-1]) && !(many && words[from-1].comma)) ||
		(end < len(words) && isNumber(words[end]) && !(many && words[end-1].comma))
}

// reference reports whether the number at is a ticket's or the like, and
// whether it may be one of many. "tickets 12 and 14" refers twice.
func reference(words []word, at int) (many, ok bool) {
	if strings.HasPrefix(words[at].plain, "#") {
		return true, true
	}
	for i := at - 1; i >= 0; i-- {
		switch w := words[i]; {
		case refers[w.plain]:
			return strings.HasSuffix(w.plain, "s"), true
		case commands[w.plain]:
			return false, true
		case !between[w.plain] && !isNumber(w):
			return false, false
		}
	}
	return false, false
}

// corrected reports whether the number at replaces one just before it, and
// which.
func corrected(words []word, at int) (from string, ok bool) {
	says := false
	for i := at - 1; i >= max(0, at-1-near); i-- {
		if isNumber(words[i]) {
			start := i
			for start > 0 && isSpelled(words[i].plain) && isSpelled(words[start-1].plain) {
				start--
			}
			return join(words[start : i+1]), says
		}
		says = says || corrects[words[i].plain]
	}
	return "", false
}

func join(words []word) string {
	all := make([]string, len(words))
	for i, w := range words {
		all[i] = w.text
	}
	return strings.Join(all, " ")
}
