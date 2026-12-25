package speakable

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
)

// Class says what kind of thing is said.
type Class string

const (
	// None means there is nothing worth saying.
	None Class = "none"
	// Decision is a question, or something waiting for approval.
	Decision  Class = "decision"
	Failure   Class = "failure"
	Blocker   Class = "blocker"
	Warning   Class = "warning"
	Milestone Class = "milestone"
	// Reply is an ordinary reply.
	Reply Class = "reply"
	// Announcement is the page's own words.
	Announcement Class = "announcement"
)

// urgency orders the classes that must be heard.
var urgency = map[Class]int{Decision: 4, Failure: 3, Blocker: 2, Warning: 1}

// Notice is a sentence that must be heard, whatever else is left out.
type Notice struct {
	Class Class
	Text  string
	// described says that the words are ours, about something on screen.
	described bool
}

func words(list string) *regexp.Regexp { return regexp.MustCompile(`(?i)(?:` + list + `)`) }

var (
	asks = words(`\?["')\]]*$|\b(?:need|needs|require|requires|await|awaits|awaiting|waiting (?:for|on)|pending|before I (?:get|have))\b.{0,40}\b(?:approv\w+|confirm\w*|decision|permission|go-ahead|sign-off|answer|input)\b|\bplease (?:confirm|approve|choose|decide|pick|review and approve|let me know)\b|\blet me know (?:if|whether|which|what|how|when)\b|\b(?:should|shall) I\b|\bdo you want\b|\bwould you (?:like|prefer|rather)\b|\bup to you\b|\byour call\b|\bapprove or (?:deny|reject)\b|\bapproval (?:needed|required|request)`)
	// fine is what mentions a failure without there being one.
	fine  = words(`\b(?:no|zero|0|without|without any|never|not any)\s+(?:\w+\s+){0,2}?(?:errors?|failures?|failed|failing|fails?|warnings?|crash\w*|risks?|blockers?|problems?)\b|\b(?:error|failure|crash|warning|exception)[- ](?:handling|messages?|types?|paths?|codes?|cases?|pages?|reporting|class(?:es)?|text|wrapping)\b|\b(?:doesn't|didn't|don't|won't|not|never) (?:fail|crash|break|panic|time out)\b|\bfail-?safe\b|\bfails? closed\b|\bnot (?:blocked|risky|dangerous)\b|\bnothing (?:is |was |has been |got )?(?:lost|leaked|exposed|broken?)\b|\bno (?:data )?(?:loss|leaks?)\b`)
	fails = words(`❌|✗|✘|🔴|\b(?:fail(?:s|ed|ing|ure|ures)?|errors?|errored|crash(?:es|ed|ing)?|panic(?:s|ked)?|broke|broken|time[sd]? out|timeout|unsuccessful\w*|aborted|rejected|refused|red)\b|\b(?:could not|couldn't|cannot|can't|unable to|won't|(?:did|does|do|is|are|was|were|has|have)(?:n't| not) (?:\w+ )?(?:pass(?:ed|ing)?|work(?:ed|ing)?|compile[ds]?|build|built|start(?:ed)?|run|finish(?:ed)?|complete[ds]?|succeed(?:ed)?|deploy(?:ed)?))\b|\b[1-9]\d* fail`)
	stops = words(`\b(?:blocked|blockers?|blocking|stuck|on hold|waiting (?:for|on)|can't (?:continue|proceed)|cannot (?:continue|proceed))\b`)
	warns = words(`⚠|🚨|\bskipp(?:ed|ing)\b|\buntested\b|\bunverified\b|\b(?:will|would|could|may|might|can)\s+(?:\w+\s+)?(?:drop|delete|erase|overwrite|wipe|destroy|lose|break)\b|\b(?:has|have|is|are|was|were) expired\b|\b(?:warnings?|caution|careful|beware|danger(?:ous)?|irreversibl[ey]|irrecoverabl[ey]|permanent(?:ly)?|destructive|insecure|vulnerab\w+|risk(?:s|y)?|breaking change|data loss|no (?:\w+ ){0,2}backups?|lose|lost|leak(?:s|ed|ing)?|exposed|compromised|expires?|expiring|important)\b|\b(?:can't|cannot|can not|won't|not) be (?:undone|recovered|reversed|restored|rolled back)\b|\bno (?:going back|way back|undo|rollback)\b|\b(?:drops?|deletes?|erases?|overwrites?|wipes?) (?:the|all|every|your|any)\b`)
)

// intends is how an agent says what it is about to do.
var intends = words(`^(?:(?:ok(?:ay)?|now|next|first|then|so|good|great|right)[,.]?\s+)*(?:let me|let's|let us|I'll|I will|I'm (?:now )?(?:going|looking|checking|reading|trying|about)|I am (?:now )?(?:going|looking|checking|reading|trying|about)|I (?:need|want) to|I should|looking|checking|reading|trying)\b`)

// Intends reports whether text only says what is about to be done.
func Intends(text content.Text) bool {
	all := sentences(text.Reveal())
	return len(all) > 0 && !slices.ContainsFunc(all, func(s string) bool { return !intends.MatchString(s) })
}

// classify is what kind of notice a sentence is, or None. A question comes
// first: the listener is waited for.
func classify(sentence string) Class {
	if asks.MatchString(sentence) {
		return Decision
	}
	// "can't be undone" is about later, not something that went wrong.
	rest := fine.ReplaceAllString(sentence, " ")
	switch blocked := stops.MatchString(rest); {
	case !blocked && warns.MatchString(rest) && !failedNow.MatchString(rest):
		return Warning
	case fails.MatchString(rest) && !blocked:
		return Failure
	case blocked:
		return Blocker
	}
	return None
}

var failedNow = words(`\b(?:fail(?:s|ed|ing|ures?)|errors?|errored|crash(?:es|ed|ing)|panic(?:s|ked)|broken?|timed out|aborted|rejected)\b`)

// sentenceEnd is a full stop and the like before a space.
var sentenceEnd = regexp.MustCompile(`[.!?]["')\]]*\s+`)

// ended is a sentence with a full stop or the like at its end.
var ended = regexp.MustCompile(`[.!?]["')\]]*$`)

// notAnEnd is a full stop that belongs to its word.
var notAnEnd = regexp.MustCompile(`(?i)(?:\b(?:e\.g|i\.e|etc|vs|approx|no|mr|ms|dr)|\b[a-z])\.\s+$`)

// longestAbbreviation is enough of the text before a full stop for notAnEnd.
const longestAbbreviation = 8

func sentences(paragraph string) []string {
	var out []string
	from := 0
	for _, at := range sentenceEnd.FindAllStringIndex(paragraph, -1) {
		next, size := utf8.DecodeRuneInString(paragraph[at[1]:])
		if size == 0 || unicode.IsLower(next) || notAnEnd.MatchString(paragraph[max(from, at[0]-longestAbbreviation):at[1]]) {
			continue
		}
		out = append(out, strings.TrimSpace(paragraph[from:at[1]]))
		from = at[1]
	}
	if last := strings.TrimSpace(paragraph[from:]); last != "" {
		out = append(out, last)
	}
	return out
}

// label is a heading for what comes next, not a sentence in itself.
func label(s string) bool {
	return strings.HasSuffix(s, ":") || (len(strings.Fields(s)) <= 3 && !strings.ContainsAny(s, ".!?"))
}

// notices are the sentences of paragraphs that must be heard. A label such
// as "Warning:" is taken with the sentence after it.
func notices(paragraphs []string) []Notice {
	var all []string
	for _, p := range paragraphs {
		all = append(all, sentences(p)...)
	}
	var out []Notice
	seen := map[string]bool{}
	for i := 0; i < len(all); i++ {
		class, text := classify(all[i]), all[i]
		if class != None && label(text) && i+1 < len(all) {
			i++
			text += " " + all[i]
			if next := classify(all[i]); urgency[next] > urgency[class] {
				class = next
			}
		}
		if class == None || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, Notice{Class: class, Text: finish(text)})
	}
	return out
}

// finish ends a sentence, so that the next isn't run into it.
func finish(s string) string {
	if s == "" || strings.ContainsRune(".!?", rune(s[len(s)-1])) {
		return s
	}
	return strings.TrimRight(s, ":;, ") + "."
}

// most is the most urgent class among ns, or otherwise.
func most(ns []Notice, otherwise Class) Class {
	class := otherwise
	for _, n := range ns {
		if urgency[n.Class] > urgency[class] {
			class = n.Class
		}
	}
	return class
}
