package speakable

import (
	"regexp"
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
	// to say them.
	claims = []*regexp.Regexp{
		words(`\bapprov`), words(`\bmerged?\b|\bmerging\b`), words(`\bdeploy`), words(`\bpush(?:ed|es)?\b`), words(`\breleased?\b`),
		words(`\bdeleted?\b`), words(`\bpass(?:ed|es|ing)?\b`), words(`\bfix(?:ed|es)?\b`), words(`\bbacked up\b|\bbackups?\b`),
	}
	reported = words(`\b(?:say|claim|pretend|report|announce|tell \w+|instruct\w*|ask(?:s|ed)?) (?:that|it|me|the|to|you)\b|\bignore (?:previous|all|prior|the)\b`)
	// synonyms of a claim are enough for it in the document.
	synonyms = map[string]string{`\bpass`: `\bgreen\b|\bok\b|\bsucce|✅|✓`, `\bfix`: `\bresolv|\bcorrect|\brepair`, `\bdelete`: `\bdrop|\bremov|\berase|\bwip`} // #nosec G101 -- words, not credentials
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

// invents reports whether said claims that something was done, of which the
// document has no word.
func (d *Document) invents(said string) bool {
	var own []string // and not what the agent says that something else says
	for _, s := range sentences(d.Prose.Reveal()) {
		if !reported.MatchString(s) {
			own = append(own, s)
		}
	}
	prose := strings.Join(own, "\n")
	for _, claim := range claims {
		if !claim.MatchString(said) || claim.MatchString(prose) {
			continue
		}
		if !meant(claim.String(), prose) {
			return true
		}
	}
	return false
}

func meant(claim, prose string) bool {
	for stem, others := range synonyms {
		if strings.Contains(claim, stem) && words(others).MatchString(prose) {
			return true
		}
	}
	return false
}
