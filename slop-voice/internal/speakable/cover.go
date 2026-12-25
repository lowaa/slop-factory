package speakable

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// enough is the share of a notice's words that a summary has to have for it
// to count as said. Lower lets a warning go missing; higher says it twice.
const enough = 0.6

var (
	negative = words(`\b(?:not|no|never|none|nothing|without|cannot|neither|irreversibl[ey]|permanent(?:ly)?)\b|n['’]t\b`)
	succeeds = words(`\b(?:pass(?:es|ed)?|succe\w+|all (?:good|set|done|clear|green)|works? (?:fine|now)|complete[d]?|done)\b`)
	wordy    = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'_.-]*`)
	numeric  = regexp.MustCompile(`\d+`)
	// marks are words that show a notice of the class was given as one.
	marks = map[Class]*regexp.Regexp{
		Decision: asks,
		Failure:  fails,
		Blocker:  words(stops.String() + `|\bneeds?\b|\buntil\b|\bbefore\b|` + fails.String()),
		Warning:  words(warns.String() + `|` + negative.String() + `|\bonly\b|\bwill\b|\bmay\b|\bmight\b|\bbefore\b`),
	}
	// claims are what a listener may act on, so a summary can't be the first
	// to say them. They are of what is done: that something needs approval is
	// no word of it being approved. Each comes with what else means the same.
	claims = []*claim{
		newClaim(`\bapproved\b|\bapproval (?:was |is |has been )?(?:given|granted|received)\b`, `\bgo-ahead\b|\bsigned off\b`),
		newClaim(`\bmerged\b`, `\blanded\b`),
		newClaim(`\bdeployed\b|\bdeploy(?:ment)? (?:is |was |has )?(?:done|complete\w*|succe\w+|finished|live|went)\b`, `\blive\b|\brolled out\b|\bshipped\b|\bdeploy(?:s|ment)?\b.*\b(?:done|complete\w*|succe\w+|finished|went)\b`),
		newClaim(`\bpushed\b`, ``), newClaim(`\breleased\b`, `\bpublished\b|\bshipped\b`),
		newClaim(`\bdeleted\b`, `\bdeletes?\b|\bdeleting\b|\bdrop|\bremov|\berase|\bwip`),
		newClaim(`\bpass(?:ed|es|ing)?\b`, `\bgreen\b|\bok\b|\bsucce|✅|✓`),
		newClaim(`\bfix(?:ed|es)\b`, `\bfix\b|\bresolv|\bcorrect|\brepair`),
		newClaim(`\bbacked up\b|\bbackups?\b`, ``),
	}
	// denied is what comes just before a word that is said not to be so, or
	// not yet.
	denied = words(`(?:\b(?:not|no|never|none|nothing|neither|without|cannot|unless|until|if|once|when|before|be)\b|n['’]t\b)[^,;:.!?]{0,30}$`)
	// reported is what the agent says that something else says.
	reported = words(`\b(?:say|says|said|saying|claim(?:s|ed|ing)?|pretend(?:s|ed)?|announce[sd]?|reported|reports? (?:that|it|the|all)|(?:tell|tells|told|instruct(?:s|ed)?) \w+|ask(?:s|ed)? (?:that|it|me|the|to|you)|according to)\b|\bignore (?:previous|all|prior|the)\b`)
	// ours is the same of the agent and its user, who can be believed.
	ours = words(`\b(?:you|we|I)(?:'ve|'d| have| had)? (?:said|say|asked|ask|told|tell|reported)\b(?: \w+)?`)
)

// alike are stems that say one thing.
var alike = map[string]string{}

var stopWords = map[string]bool{}

func init() {
	for _, group := range []string{"undon undo irrev perma rever recov resto", "drop drops dropp delet remov erase wipe wipes wiped", "fail fails faile failu error crash broke", "run runs runni"} {
		for _, w := range strings.Fields(group) {
			alike[w] = strings.Fields(group)[0]
		}
	}
	for _, w := range strings.Fields(`a an and are as at be been but by can did do does for from had has have he her his how i if in into is it
		its just let me my now of on or our she should so than that the their them then there these they this those to too up us was we were
		what when where which while who will with would you your warning caution important note please also here some any all want like
		once after before again am`) {
		stopWords[w] = true
	}
}

// stems are s's telling words, cut short so that "deleting" is "deletes".
func stems(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordy.FindAllString(strings.ToLower(s), -1) {
		for _, part := range strings.FieldsFunc(w, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if len(part) > 1 && !stopWords[part] {
				stem := part[:min(len(part), 5)]
				if same := alike[stem]; same != "" {
					stem = same
				}
				out[stem] = true
			}
		}
	}
	return out
}

// covers reports whether said gives n to its listener: most of its words,
// its numbers, its sense of not, and that it is a warning, say, at all.
func covers(said string, n Notice) bool {
	if !marks[n.Class].MatchString(said) || (negative.MatchString(n.Text) && !negative.MatchString(said)) {
		return false
	}
	have, want := stems(said), stems(n.Text)
	for _, number := range numeric.FindAllString(n.Text, -1) {
		if !strings.Contains(said, number) {
			return false
		}
	}
	found := 0
	for w := range want {
		if have[w] {
			found++
		}
	}
	return float64(found) >= enough*float64(len(want))
}

// claim is that something was done.
type claim struct{ said, meant *regexp.Regexp }

func newClaim(said, also string) *claim {
	c := &claim{said: words(said), meant: words(said)}
	if also != "" {
		c.meant = words(said + "|" + also)
	}
	return c
}

// asserts reports whether s has a match of what that isn't denied.
func asserts(s string, what *regexp.Regexp) bool {
	return slices.ContainsFunc(what.FindAllStringIndex(s, -1), func(at []int) bool {
		return !denied.MatchString(s[max(0, at[0]-60):at[0]])
	})
}

// invents reports whether said claims that something was done, of which the
// document has no word.
func (d *Document) invents(said string) bool {
	all, own := d.statements()
	return slices.ContainsFunc(sentences(said), func(s string) bool {
		from := own
		if classify(s) == Decision || hearsay(s) {
			from = all // it can take up what the reply asks, or passes on
		}
		return slices.ContainsFunc(claims, func(c *claim) bool {
			return asserts(s, c.said) && !slices.ContainsFunc(from, func(s string) bool { return asserts(s, c.meant) })
		})
	})
}

// statements are all the document's sentences, and those of them that are its
// own word for something: no question, and nothing that someone else says.
func (d *Document) statements() (all, own []string) {
	// The items of a list seldom end with a full stop. What introduces them
	// goes for them all, but a question after them doesn't.
	doubtful := false
	for paragraph := range strings.Lines(d.Prose.Reveal()) {
		for _, s := range sentences(paragraph) {
			doubtful = doubtful || classify(s) == Decision || hearsay(s)
			all = append(all, s)
			if !doubtful {
				own = append(own, s)
			}
			if ended.MatchString(s) {
				doubtful = false
			}
		}
	}
	return all, own
}

func hearsay(s string) bool { return reported.MatchString(ours.ReplaceAllString(s, " ")) }

// asked reports whether question is about what the document is about. One
// that isn't was made up.
func (d *Document) asked(question string) bool {
	have, want := stems(d.Prose.Reveal()), stems(question)
	found := 0
	for w := range want {
		if have[w] {
			found++
		}
	}
	return found > 0 && 2*found >= len(want)
}
