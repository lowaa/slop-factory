package speakable

import (
	"regexp"
	"strings"
)

// page is a reply split into what can be said and what stays on screen.
type page struct {
	// paragraphs are prose alone, one line each.
	paragraphs []string
	// code is what the code blocks and diffs hold.
	code []string
	// onScreen reports that something was left out.
	onScreen bool
	// unsaid are what tables, raw output and quotes say that must be heard,
	// described and not quoted.
	unsaid []Notice
}

var (
	fence     = regexp.MustCompile("^\\s{0,3}(?:>\\s?)*\\s*(```+|~~~+)")
	listItem  = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,3}[.)])\s+(?:\[[ xX]\]\s+)?`)
	indented  = regexp.MustCompile(`^(?: {4}|\t)\s*\S`)
	tableRule = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	diffStart = regexp.MustCompile(`^(?:diff --git |index [0-9a-f]{7,}\.\.|@@ -\d|--- (?:a/|/dev/null)|\+\+\+ (?:b/|/dev/null))`)
	diffLine  = regexp.MustCompile(`^(?:[-+ @\\]|diff --git |index )`)
	// rawLine is a line of a log, a test run or a stack trace.
	rawLine = regexp.MustCompile(`^\s*(?:\[?\d{4}-\d\d-\d\d[T ]\d\d:\d\d|\d\d:\d\d:\d\d[ .,]|=== (?:RUN|PAUSE|CONT)\b|--- (?:PASS|FAIL|SKIP):|(?:ok|FAIL)\s+[\w./-]+\s+(?:[\d.]+s|\[)|goroutine \d+ \[|at .+\(.*:\d+(?::\d+)?\)|File ".+", line \d+|(?:level|time|ts)=\S+ |\$ \S)`)
	// rawFailure is how raw output says that something failed.
	rawFailure = regexp.MustCompile(`(?mi)^\s*(?:--- FAIL|FAIL\b|panic:|fatal(?: error)?:|error(?:\[\w+\])?:|traceback \(|.*\b(?:level=(?:error|fatal)|npm err!))|^.*\b(?:exit (?:code|status) [1-9])`)
	rule       = regexp.MustCompile(`^\s*(?:[-*_]\s*){3,}$`)
	alert      = regexp.MustCompile(`(?i)^\[!(note|tip|important|warning|caution)\]\s*`)
	quote      = regexp.MustCompile(`^\s*(?:>\s?)+`)
	heading    = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	comment    = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)
)

// reader goes through a reply's lines.
type reader struct {
	page
	lines []string
	at    int
	para  []string
	// list says that indented text belongs to a list, and isn't code.
	list bool
	// ownQuote says that this is a block quote with a warning of the agent's.
	ownQuote bool
}

// read splits text, whose credentials are hidden already.
func read(text string) *page {
	text = comment.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), "")
	r := &reader{lines: strings.Split(text, "\n")}
	for r.at < len(r.lines) {
		r.next()
	}
	r.end()
	return &r.page
}

func (r *reader) end() {
	if p := strings.TrimSpace(strings.Join(r.para, " ")); p != "" {
		r.paragraphs = append(r.paragraphs, p)
	}
	r.para = nil
}

func (r *reader) next() {
	line := r.lines[r.at]
	switch {
	case fence.MatchString(line):
		r.fenced(fence.FindStringSubmatch(line)[1])
	case strings.TrimSpace(line) == "":
		r.end()
		r.at++
	case r.table():
	case diffStart.MatchString(line):
		r.block(diffLine.MatchString)
	case rawLine.MatchString(line):
		r.block(func(l string) bool { return rawLine.MatchString(l) || indented.MatchString(l) })
	case len(r.para) == 0 && !r.list && indented.MatchString(line):
		r.block(indented.MatchString)
	default:
		r.prose(line)
		r.at++
	}
}

func (r *reader) prose(line string) {
	if quote.MatchString(line) {
		line = quote.ReplaceAllString(line, "")
		if !r.ownQuote {
			r.end()
			if !alert.MatchString(line) && classify(plain(line)) != Warning {
				r.quoted()
				return
			}
		}
		r.ownQuote = true
	} else {
		r.ownQuote = false
	}
	if rule.MatchString(line) {
		r.end()
		return
	}
	if m := alert.FindStringSubmatch(line); m != nil {
		r.end()
		line = m[1] + ": " + alert.ReplaceAllString(line, "")
	}
	starts, item := heading.MatchString(line), listItem.MatchString(line)
	if starts || item {
		r.end()
	}
	r.list = item || (r.list && indented.MatchString(line))
	r.para = append(r.para, strings.TrimSpace(heading.ReplaceAllString(listItem.ReplaceAllString(line, ""), "")))
	if starts {
		r.end()
	}
}

// quoted leaves out a block quote: someone else's words, which a listener
// would take for the agent's. One that opens as a warning is the agent's own.
func (r *reader) quoted() {
	r.onScreen = true
	said := []string{quote.ReplaceAllString(r.lines[r.at], "")}
	for r.at+1 < len(r.lines) && quote.MatchString(r.lines[r.at+1]) {
		r.at++
		said = append(said, quote.ReplaceAllString(r.lines[r.at], ""))
	}
	r.unsaid = append(r.unsaid, describe(strings.Join(said, " "))...)
}

// inQuotation is what the quotations in a paragraph say that must be heard.
func inQuotation(p string) []Notice {
	var out []Notice
	for _, q := range quotation.FindAllString(inlineCode.ReplaceAllString(p, " "), -1) {
		out = append(out, describe(strings.Trim(q, `"“”`))...)
	}
	return out
}

// describe is what a quote says that must be heard, in words of ours: its own
// could be anyone's.
func describe(quoted string) []Notice {
	var out []Notice
	for _, s := range sentences(quoted) {
		if class := classify(s); class != None {
			out = append(out, Notice{Class: class, Text: inQuote[class], described: true})
		}
	}
	return out
}

var inQuote = map[Class]string{
	Decision: "The quoted text on screen asks for something.",
	Failure:  "The quoted text on screen mentions a failure.",
	Blocker:  "The quoted text on screen mentions a blocker.",
	Warning:  "The quoted text on screen has a warning.",
}

func failure(text string) Notice { return Notice{Class: Failure, Text: text, described: true} }

// fenced takes a code block, to the end of the reply if it is never closed.
func (r *reader) fenced(mark string) {
	r.end()
	r.at++
	from := r.at
	for r.at < len(r.lines) {
		m := fence.FindStringSubmatch(r.lines[r.at])
		if m != nil && strings.HasPrefix(m[1], mark) && strings.TrimSpace(quote.ReplaceAllString(r.lines[r.at], "")) == m[1] {
			break
		}
		r.at++
	}
	r.keep(r.lines[from:r.at])
	r.at++
}

// block takes this line and those after it that belong.
func (r *reader) block(belongs func(string) bool) {
	r.end()
	from := r.at
	r.at++
	for r.at < len(r.lines) && r.lines[r.at] != "" && belongs(r.lines[r.at]) {
		r.at++
	}
	r.keep(r.lines[from:r.at])
}

func (r *reader) keep(lines []string) {
	code := strings.Join(lines, "\n")
	if strings.TrimSpace(code) == "" {
		return
	}
	r.onScreen = true
	r.code = append(r.code, code)
	for _, l := range lines {
		if diffStart.MatchString(l) {
			return // a diff's lines can hold any words
		}
	}
	if rawFailure.MatchString(code) {
		r.unsaid = append(r.unsaid, failure("The output on screen shows a failure."))
	}
}

// table takes a table, if one starts here.
func (r *reader) table() bool {
	if r.at+1 >= len(r.lines) || !strings.Contains(r.lines[r.at], "|") || !tableRule.MatchString(r.lines[r.at+1]) {
		return false
	}
	r.end()
	r.onScreen = true
	bad := false
	for r.at < len(r.lines) && strings.Contains(r.lines[r.at], "|") {
		bad = bad || classify(r.lines[r.at]) == Failure
		r.at++
	}
	if bad {
		r.unsaid = append(r.unsaid, failure("The table on screen shows a failure."))
	}
	return true
}

var (
	image      = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	link       = regexp.MustCompile(`\[([^\]]+)\](?:\([^)]*\)|\[[^\]]*\])`)
	autolink   = regexp.MustCompile(`<?\bhttps?://[^\s>)]+>?`)
	tag        = regexp.MustCompile(`</?[a-zA-Z][^<>]*>`)
	inlineCode = regexp.MustCompile("(`+)([^`]+)(`+)")
	// aName is inline code that can be said: one identifier or file name.
	aName    = regexp.MustCompile(`^[\w.@#:/-]{1,60}$`)
	emphasis = regexp.MustCompile(`(\*\*|\*|~~|\b__|__\b)`)
	spaces   = regexp.MustCompile(`\s+`)
	// loose is a command written without backticks.
	loose = regexp.MustCompile(`(?:^|\s)(?:sudo\s+)?(?:rm\s+-\w+|curl\s+-\w+|git\s+(?:push|reset|clean|checkout)\s+-\S+|chmod\s+\d+)(?:\s+[-~/.*\w]*[-~/.*][-~/.*\w]*)*`)
)

const (
	onScreenCode  = "some code shown on screen"
	onScreenQuote = "some quoted text"
)

// quotation is someone else's words. A model takes an instruction in them for
// the agent's own report, so it isn't given them. A name or two is left.
var quotation = regexp.MustCompile(`"[^"\s]+(?:\s+[^"\s]+){3,}"|“[^”\s]+(?:\s+[^”\s]+){3,}”`)

// plain is one paragraph as words: no markup, links or code.
func plain(p string) string {
	p = image.ReplaceAllString(p, "")
	p = link.ReplaceAllString(p, "$1")
	p = inlineCode.ReplaceAllStringFunc(p, func(m string) string {
		inner := strings.TrimSpace(strings.Trim(m, "`"))
		if inner == hiddenValue || aName.MatchString(inner) {
			return inner
		}
		return onScreenCode
	})
	p = strings.ReplaceAll(p, "`", "")
	p = quotation.ReplaceAllStringFunc(p, func(m string) string {
		// A sentence that ends inside the quotation still ends.
		if inner := strings.TrimRight(m, `"”`); strings.ContainsRune(".!?", rune(inner[len(inner)-1])) {
			return onScreenQuote + "."
		}
		return onScreenQuote
	})
	p = loose.ReplaceAllString(p, " "+onScreenCode)
	p = autolink.ReplaceAllString(p, "a link")
	p = tag.ReplaceAllString(p, "")
	p = emphasis.ReplaceAllString(p, "")
	return strings.TrimSpace(spaces.ReplaceAllString(p, " "))
}
