package speakable

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// hiddenValue is said in a credential's place, so that a warning about one
// still makes sense.
const hiddenValue = "a hidden value"

const (
	// labelWords name a credential in prose or a setting.
	labelWords = `(?:pass(?:word|wd|phrase|code)?|secret(?:[ _-]?(?:access[ _-]?)?key)?|(?:api|access|auth|private|signing|encryption)[ _-]?key|(?:access|auth|bearer|refresh|session|id|api)?[ _-]?token|credentials?|pin|pwd|otp|(?:one[ -]time|verification|2fa|mfa|login|recovery|security)[ _-]?code)`
	// longToken is the length from which mixed letters and digits are taken
	// for a credential. A commit's hash is caught too, and no loss to a listener.
	longToken = 20
)

var (
	pemBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?(?:-----END [A-Z0-9 ]+-----|$)`)
	// known are formats that say what they are.
	known = regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|sk-|pk_live_|[rs]k_(?:live|test)_|xox[abeoprs]-|xapp-|npm_|pypi-|hf_|dckr_pat_|tskey-|AIza|SG\.|A(?:KIA|SIA)|eyJ)[\w.~+/=-]{6,}`)
	// scheme is an HTTP credential.
	scheme   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[\w.~+/=-]{8,}`)
	userinfo = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s@]+@`)
	query    = regexp.MustCompile(`([?&][\w-]*(?i:token|key|secret|sig|signature|password|code)=)[^&\s)>"'` + "`]+")
	// cookie is a session's, as a header or in passing.
	cookie   = regexp.MustCompile(`(?i)\b((?:set-)?cookie:\s*|(?:session(?:[_-]?id)?|sid)=)[^\s"'` + "`" + `][^\n"'` + "`" + `]*`)
	labelled = regexp.MustCompile(`(?i)(\b[\w-]*?` + labelWords + "[\"'`*_]*" + `(?:\s*(?:=|:=|:)[*_]*\s*|\s*\(\s*|\s+(?:is|was|to|of)\s+)(?:now\s+|(?:re)?set to\s+|changed to\s+)?)(` +
		"`[^`\n]+`|\"[^\"\n]+\"|'[^'\n]+'|" + `[^\s,;)]+)`)
	// repeats is a label with its value hidden, which says the same twice.
	repeats = regexp.MustCompile(`(?i)(\b` + labelWords + "[\"'`*_]*" + `) (?:["'` + "`" + `]*)` + hiddenValue + `\b["'` + "`" + `]*`)
	token   = regexp.MustCompile(fmt.Sprintf(`[A-Za-z0-9_+/=-]{%d,}`, longToken))
)

// notValues are words that say how a credential is, after "token: ", say.
var notValues = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the not no none missing invalid expired expires expiring required optional
		revoked rotated leaked exposed set unset empty blank wrong correct valid stored kept needed read written being
		still now in on at from for by only never always hidden redacted ok fine your my its their this that it`) {
		notValues[w] = true
	}
}

// hide replaces the credentials in s. It goes by a value's form, or by what
// the text calls it, and a value found once is hidden wherever else it is.
func hide(s string) string {
	s = pemBlock.ReplaceAllString(s, hiddenValue)
	var values []string
	s = labelled.ReplaceAllStringFunc(s, func(m string) string {
		parts := labelled.FindStringSubmatch(m)
		value, end := bare(parts[2])
		if !secretValue(parts[1], parts[2], value) {
			return m
		}
		values = append(values, value)
		return parts[1] + hiddenValue + end
	})
	s = hideAgain(s, values)
	s = cookie.ReplaceAllString(s, "${1}"+hiddenValue)
	s = userinfo.ReplaceAllString(s, "${1}")
	s = query.ReplaceAllString(s, "${1}hidden")
	s = scheme.ReplaceAllString(s, hiddenValue)
	s = known.ReplaceAllString(s, hiddenValue)
	s = token.ReplaceAllStringFunc(s, func(m string) string {
		if random(m) {
			return hiddenValue
		}
		return m
	})
	return repeats.ReplaceAllString(s, "$1")
}

// bare is value without its quotes, and the sentence's own ending.
func bare(value string) (inner, end string) {
	if n := len(value); n > 2 && strings.ContainsRune("`\"'", rune(value[0])) {
		return value[1 : n-1], ""
	}
	inner = strings.TrimRight(value, ".!?*_")
	return inner, value[len(inner):]
}

// secretValue tells "the password is hunter2" from "the password is wrong".
func secretValue(label, raw, value string) bool {
	if value == "" || value == hiddenValue || notValues[strings.ToLower(value)] {
		return false
	}
	assigned := strings.ContainsAny(label, "=:")
	quoted := raw != value && strings.ContainsRune("`\"'", rune(raw[0]))
	return assigned || quoted || strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' && r != '\'' })
}

// wordRun is what most values are one of.
var wordRun = regexp.MustCompile(`[\p{L}\p{Nd}_]+`)

// hideAgain hides values wherever else they stand. Those of one word go in a
// single pass, or a reply with thousands would take minutes.
func hideAgain(s string, values []string) string {
	plainWords, others := map[string]bool{}, map[string]bool{}
	for _, v := range values {
		switch {
		case len(v) < 4:
		case wordRun.FindString(v) == v:
			plainWords[v] = true
		default:
			others[v] = true
		}
	}
	for v := range others {
		s = replaceWord(s, v)
	}
	if len(plainWords) == 0 {
		return s
	}
	return wordRun.ReplaceAllStringFunc(s, func(w string) string {
		if plainWords[w] {
			return hiddenValue
		}
		return w
	})
}

// replaceWord hides v where it stands alone: inside a longer word it is
// something else.
func replaceWord(s, v string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, v)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(v)
		b.WriteString(s[:i])
		if wordAt(s, i-1) || wordAt(s, end) {
			b.WriteString(v)
		} else {
			b.WriteString(hiddenValue)
		}
		s = s[end:]
	}
}

func wordAt(s string, i int) bool {
	return i >= 0 && i < len(s) && (s[i] == '_' || unicode.IsLetter(rune(s[i])) || unicode.IsDigit(rune(s[i])))
}

// random tells a generated string from a long name or path: it mixes
// letters and digits throughout, or cases in a way no name does.
func random(s string) bool {
	run, longest, digits, letters, turns := 0, 0, 0, 0, 0
	var before rune
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits++
			run = 0
		case unicode.IsLetter(r):
			letters++
			run++
			longest = max(longest, run)
		default:
			run = 0
		}
		if before != 0 && kindOf(before) != kindOf(r) {
			turns++
		}
		before = r
	}
	if letters == 0 {
		return false
	}
	// A name's parts are words: long runs of letters and few changes.
	return (digits >= 3 && turns*4 >= len(s)) || (digits > 0 && longest < 8 && turns*5 >= len(s)) || turns*9 >= len(s)*4
}

func kindOf(r rune) int {
	switch {
	case unicode.IsDigit(r):
		return 1
	case unicode.IsUpper(r):
		return 2
	case unicode.IsLower(r):
		return 3
	}
	return 4
}
