// Package spoken turns written text into the words a person would say for it:
// numbers, versions, paths, names in code and the like.
package spoken

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Token is a word to say, or a mark that shapes how the words around it are
// said.
type Token struct {
	Word string
	// Letters means to say Word's letters one by one.
	Letters bool
	// Mark is one of , . ! ? ; : — ( ) “ ” or 0 for a word.
	Mark rune
}

// Known tells whether a word is to be left as it is written, since it is known
// how to say it. Words are asked about whole first, then in their parts.
type Known func(word string) bool

// Tokens is text as it is said.
func Tokens(text string, known Known) []Token {
	s := &speaker{known: known}
	for chunk := range strings.FieldsSeq(tidy.Replace(text)) {
		s.chunk(chunk)
	}
	return s.said
}

var tidy = strings.NewReplacer(
	"‘", "'", "’", "'", "`", "", "*", "", "…", ". ", "...", ". ", "\u00a0", " ", "\u200b", "",
	"—", " — ", " - ", " — ", " -- ", " — ", "→", " to ", "×", " times ", "≈", " about ", "≤", " at most ", "≥", " at least ",
)

const (
	before = `("“[{<`
	after  = `)"”]}>,.!?;:`
)

type speaker struct {
	known Known
	said  []Token
	// counted is what the last chunk's number was, if it was one.
	counted string
}

func (s *speaker) say(words ...string) {
	for _, w := range words {
		s.said = append(s.said, Token{Word: w})
	}
}

func (s *speaker) mark(r rune) {
	switch r {
	case '[', '{':
		r = '('
	case ']', '}':
		r = ')'
	case '<', '>', '"':
		return
	}
	if n := len(s.said); n > 0 && s.said[n-1].Mark == r {
		return
	}
	s.said = append(s.said, Token{Mark: r})
}

// chunk is what stood between spaces.
func (s *speaker) chunk(c string) {
	if c == "—" || c == "–" || c == "-" {
		s.mark('—')
		return
	}
	if s.known(c) {
		s.say(c)
		return
	}
	for c != "" && strings.ContainsRune(before, first(c)) {
		s.mark(first(c))
		c = c[len(string(first(c))):]
	}
	core := strings.TrimRight(c, after)
	marks := c[len(core):]
	for _, r := range []string{"!", "?", ")"} { // C++ and the like keep theirs
		if marks != "" && s.known(core+r) {
			core, marks = core+r, strings.TrimPrefix(marks, r)
		}
	}
	if short, ok := abbreviations[strings.ToLower(core)]; ok && !s.known(core) {
		s.say(short...)
		core, marks = "", strings.TrimPrefix(marks, ".")
	}
	counted := s.counted
	s.counted = ""
	if core != "" {
		s.core(core, counted)
	}
	for _, r := range marks {
		s.mark(r)
		s.counted = ""
	}
}

func first(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

var abbreviations = map[string][]string{
	"e.g": {"for", "example"}, "i.e": {"that", "is"}, "etc": {"et", "cetera"}, "vs": {"versus"}, "approx": {"approximately"},
}

// units are said in full after a number: one of it, then several.
var units = map[string][2]string{
	"ms": {"millisecond", "milliseconds"}, "s": {"second", "seconds"}, "sec": {"second", "seconds"}, "min": {"minute", "minutes"},
	"m": {"minute", "minutes"}, "h": {"hour", "hours"}, "d": {"day", "days"},
	"B": {"byte", "bytes"}, "kB": {"kilobyte", "kilobytes"}, "KB": {"kilobyte", "kilobytes"}, "MB": {"megabyte", "megabytes"},
	"GB": {"gigabyte", "gigabytes"}, "TB": {"terabyte", "terabytes"}, "KiB": {"kibibyte", "kibibytes"},
	"MiB": {"mebibyte", "mebibytes"}, "GiB": {"gibibyte", "gibibytes"},
	"Hz": {"hertz", "hertz"}, "kHz": {"kilohertz", "kilohertz"}, "MHz": {"megahertz", "megahertz"}, "GHz": {"gigahertz", "gigahertz"},
	"mm": {"millimetre", "millimetres"}, "cm": {"centimetre", "centimetres"}, "km": {"kilometre", "kilometres"}, "kg": {"kilogram", "kilograms"},
	"px": {"pixel", "pixels"}, "k": {"thousand", "thousand"}, "K": {"thousand", "thousand"}, "M": {"million", "million"},
	"x": {"times", "times"}, "%": {"percent", "percent"},
}

// apart are the units that are one after a space too: the rest are more
// often a word or a name there.
var apart = strings.Fields("ms kB KB MB GB TB KiB MiB GiB Hz kHz MHz GHz mm cm km kg px %")

var money = map[string][2]string{"$": {"dollar", "dollars"}, "£": {"pound", "pounds"}, "€": {"euro", "euros"}}

var (
	date     = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)$`)
	clock    = regexp.MustCompile(`^(\d{1,2}):(\d\d)$`)
	numeric  = regexp.MustCompile(`^(#|~|[$£€])?([-−+])?(\d+|\d{1,3}(?:,\d{3})+)(?:\.(\d+))?([A-Za-z%]+)?$`)
	version  = regexp.MustCompile(`^[vV]?(\d+(?:\.\d+){2,})$`)
	between  = regexp.MustCompile(`^(\d[\d.,]*)[-–](\d[\d.,]*)([A-Za-z%]+)?$`)
	commit   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	dotted   = regexp.MustCompile(`^(?:[A-Za-z]\.)+[A-Za-z]$`)
	scheme   = regexp.MustCompile(`^[a-z]+://`)
	plain    = regexp.MustCompile(`^\pL+(?:'\pL+)*'?$`)
	splitter = regexp.MustCompile(`\d+(?:\.\d+)+|[\d\pL]+(?:'\pL+)*|[^\d\pL]`)
	mixed    = regexp.MustCompile(`\d+|\D+`)
)

// core is a chunk without the marks around it.
func (s *speaker) core(c, counted string) {
	if s.known(c) {
		s.say(c)
		return
	}
	if u, ok := units[c]; ok && counted != "" && slices.Contains(apart, c) {
		s.say(plural(u, counted))
		return
	}
	if s.numeric(c) || s.pattern(c) {
		return
	}
	if plain.MatchString(c) {
		s.name(c)
		return
	}
	base, owner := strings.CutSuffix(c, "'s")
	s.parts(strings.TrimPrefix(scheme.ReplaceAllString(base, ""), "./"))
	if n := len(s.said); owner && n > 0 && s.said[n-1].Word != "" {
		s.said[n-1].Word += "'s"
	}
}

func plural(u [2]string, count string) string {
	if count == "1" {
		return u[0]
	}
	return u[1]
}

func (s *speaker) numeric(c string) bool {
	m := numeric.FindStringSubmatch(c)
	if m == nil {
		return false
	}
	sign, minus, digits, fraction, unit := m[1], m[2], strings.ReplaceAll(m[3], ",", ""), m[4], m[5]
	u, isUnit := units[unit]
	nth := fraction == "" && slices.Contains([]string{"st", "nd", "rd", "th"}, unit)
	if unit != "" && !isUnit && !nth {
		return false
	}
	s.signs(sign, minus)
	count := digits
	switch {
	case fraction != "":
		s.say(decimal(digits, fraction)...)
		count += "." + fraction
	case nth:
		if n, err := strconv.ParseInt(digits, 10, 64); err == nil && n < maxCardinal {
			s.say(ordinal(n)...)
			return true
		}
		return false
	case m[1]+m[2]+unit == "" && !strings.Contains(m[3], ",") && isYear(digits):
		n, _ := strconv.ParseInt(digits, 10, 64) // four digits
		s.say(year(n)...)
	default:
		s.say(whole(digits)...)
	}
	if isUnit {
		s.say(plural(u, count))
	}
	if u, ok := money[sign]; ok {
		s.say(plural(u, count))
	}
	s.counted = count
	return true
}

// signs says what is in front of a number.
func (s *speaker) signs(sign, minus string) {
	switch sign {
	case "#":
		s.say("number")
	case "~":
		s.say("about")
	}
	switch minus {
	case "+":
		s.say("plus")
	case "-", "−":
		s.say("minus")
	}
}

func (s *speaker) pattern(c string) bool {
	if m := date.FindStringSubmatch(c); m != nil {
		return s.date(m)
	}
	if m := clock.FindStringSubmatch(c); m != nil && isTime(m[1], m[2]) {
		s.time(m[1], m[2])
		return true
	}
	if m := version.FindStringSubmatch(c); m != nil {
		if c != m[1] {
			s.say("version")
		}
		s.points(m[1])
		return true
	}
	if m := between.FindStringSubmatch(c); m != nil {
		s.core(m[1], "")
		s.say("to")
		s.core(m[2]+m[3], "")
		return true
	}
	if commit.MatchString(c) && strings.ContainsAny(c, "0123456789") && strings.ContainsAny(c, "abcdef") {
		s.spell(c[:7]) // as much as anyone reads out
		return true
	}
	if dotted.MatchString(c) {
		s.said = append(s.said, Token{Word: strings.ReplaceAll(c, ".", ""), Letters: true})
		return true
	}
	return false
}

func (s *speaker) date(m []string) bool {
	y, _ := strconv.ParseInt(m[1], 10, 64) // digits, by the pattern, as the others
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.ParseInt(m[3], 10, 64)
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return false
	}
	s.say("the")
	s.say(ordinal(day)...)
	s.say("of", months[month-1])
	s.say(year(y)...)
	return true
}

func isTime(hour, minute string) bool {
	h, _ := strconv.Atoi(hour) // two digits at most
	return h < 24 && minute < "60"
}

func (s *speaker) time(hour, minute string) {
	if len(hour) == 2 {
		hour = strings.TrimPrefix(hour, "0")
	}
	s.say(whole(hour)...)
	switch {
	case minute == "00":
		s.say("o'clock")
	case minute[0] == '0':
		s.say("oh", small[minute[1]-'0'])
	default:
		s.say(whole(minute)...)
	}
}

func (s *speaker) points(v string) {
	for i, n := range strings.Split(v, ".") {
		if i > 0 {
			s.say("point")
		}
		s.say(whole(n)...)
	}
}

func (s *speaker) spell(c string) {
	for _, r := range c {
		if unicode.IsDigit(r) {
			s.say(small[r-'0'])
			continue
		}
		s.said = append(s.said, Token{Word: string(r), Letters: true})
	}
}

// symbols are said when they are in the middle of something: a path, say.
var symbols = map[string]string{
	"/": "slash", "\\": "backslash", ".": "dot", "@": "at", "&": "and", "+": "plus", "=": "equals", "%": "percent", "#": "hash", "~": "tilde",
	"<": "less than", ">": "more than", "$": "dollar", "|": "or",
}

// parts says c piece by piece.
func (s *speaker) parts(c string) {
	all := splitter.FindAllString(c, -1)
	for i, p := range all {
		switch {
		case s.known(p):
			s.say(p)
		case strings.Contains(p, ".") && p != ".":
			s.points(p)
		case unicode.IsLetter(first(p)) || unicode.IsDigit(first(p)):
			s.run(p)
		case p == "." && i == 0 || p == "/" && (i == 0 || i == len(all)-1):
			// .gitignore, /etc and docs/ go without it.
		case symbols[p] != "":
			s.say(strings.Fields(symbols[p])...)
		}
	}
}

// run is letters and digits together, as in int64.
func (s *speaker) run(c string) {
	for _, p := range mixed.FindAllString(c, -1) {
		switch {
		case s.known(p):
			s.say(p)
		case p[0] >= '0' && p[0] <= '9':
			s.say(whole(p)...)
		default:
			s.name(p)
		}
	}
}

// name says letters alone, which may be several words run together.
func (s *speaker) name(c string) {
	start := 0
	letters := []rune(c)
	for i := 1; i < len(letters); i++ {
		up, was := unicode.IsUpper(letters[i]), unicode.IsUpper(letters[i-1])
		// fooBar, and HTTPServer, but not PRs.
		next := i+1 < len(letters) && unicode.IsLower(letters[i+1]) && string(letters[i+1:]) != "s"
		if up && (!was || next) {
			s.say(string(letters[start:i]))
			start = i
		}
	}
	s.say(string(letters[start:]))
}
