package mergeguard

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var errNoRepo = errors.New("mergeguard: no repository to ask")

// ghPRValueOptions are `gh pr`'s options, before its subcommand, that take
// a separate argument.
var ghPRValueOptions = []string{"-R", "--repo"}

// ghAPIValueOptions are `gh api`'s options that take a separate argument,
// other than the method and fields, which are read.
var ghAPIValueOptions = []string{"-H", "--header", "-q", "--jq", "-t", "--template", "--hostname", "-p", "--preview", "--cache", "--input"}

var (
	// restMerge matches the REST endpoints that merge: a pull request's
	// merge, and the merge-a-branch endpoint.
	// GitLab's merge-request merge is there too.
	restMerge = regexp.MustCompile(`(?i)(^|/)(pulls/[^/?]+/merge|repos/[^/?]+/[^/?]+/merges|merge_requests/[^/?]+/merge)/?(\?|$)`)
	// graphQLMerge matches the GraphQL mutations that merge, or queue or
	// arm a merge.
	graphQLMerge = regexp.MustCompile(`(?i)\b(mergePullRequest|enablePullRequestAutoMerge|enqueuePullRequest|mergeBranch)\b`)
)

// graphQLTarget is a GraphQL merge's: it names its pull request by a node
// id, which the guard doesn't look up.
var graphQLTarget = &Target{Unknown: "it is a GraphQL merge, which names its pull request by an id the guard doesn't read"}

func (s *scan) gh(args []word) {
	i := firstPositional(args, ghPRValueOptions)
	if i < 0 {
		return
	}
	if !args[i].ok {
		s.opaque("gh's command is computed")
		return
	}
	rest := args[i+1:]
	switch args[i].val {
	case "pr":
		j := firstPositional(rest, ghPRValueOptions)
		if j < 0 {
			return
		}
		if !rest[j].ok {
			s.opaque("gh pr's subcommand is computed")
			return
		}
		if rest[j].val == "merge" {
			s.findPR(KindPRMerge, "gh pr merge", s.prTarget(ghCLI, rest[j+1:], repoOption(args)))
		}
	case "api":
		s.ghAPI(ghCLI, rest)
	}
}

func (s *scan) glab(args []word) {
	i := firstPositional(args, ghPRValueOptions)
	if i < 0 {
		return
	}
	rest := args[i+1:]
	switch args[i].val {
	case "mr":
		if j := firstPositional(rest, ghPRValueOptions); j >= 0 && rest[j].val == "merge" {
			s.findPR(KindPRMerge, "glab mr merge", s.prTarget(glabCLI, rest[j+1:], repoOption(args)))
		}
	case "api":
		s.ghAPI(glabCLI, rest) // the same shape as gh api
	}
}

// firstPositional is the index of the first argument that isn't an option
// (or an option's value), -1 when there is none.
func firstPositional(args []word, values []string) int {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.ok || !strings.HasPrefix(a.val, "-") {
			return i
		}
		if slices.Contains(values, a.val) {
			i++
		}
	}
	return -1
}

// ghAPI classifies `gh api <endpoint>`: a REST merge endpoint called with
// a method that writes, or a GraphQL merge mutation.
func (s *scan) ghAPI(cli *forgeCLI, args []word) {
	a := parseGHAPI(args)
	if a.endpoint == nil {
		return
	}
	if !a.endpoint.ok {
		s.opaque("gh api's endpoint is computed")
		return
	}
	ep := a.endpoint.val
	switch {
	case strings.EqualFold(strings.Trim(ep, "/"), "graphql"):
		if a.input {
			s.findPR(KindAPIMerge, "gh api graphql --input: the guard can't read the query, which may merge", graphQLTarget)
			return
		}
		for _, f := range a.fields {
			if strings.Contains(f.text(), "=@") {
				s.findPR(KindAPIMerge, "gh api graphql with the query read from a file, which may merge", graphQLTarget)
				return
			}
			if graphQLMerge.MatchString(f.text()) {
				s.findPR(KindAPIMerge, "gh api graphql with a merge mutation", graphQLTarget)
				return
			}
		}
	case restMerge.MatchString(ep) && a.method != "GET" && a.method != "HEAD":
		s.findPR(KindAPIMerge, "gh api "+ep, s.ghAPITarget(cli, ep, a.hostname))
	}
}

// text is the word's value; for a computed word, its literal parts with
// quotes resolved and a placeholder for each expansion, so
// "https://.../pulls/$N/merge" still reads as the URL it is.
func (w *word) text() string {
	if w.ok {
		return w.val
	}
	var b strings.Builder
	var add func(parts []syntax.WordPart)
	add = func(parts []syntax.WordPart) {
		for _, part := range parts {
			switch p := part.(type) {
			case *syntax.Lit:
				b.WriteString(p.Value)
			case *syntax.SglQuoted:
				b.WriteString(p.Value)
			case *syntax.DblQuoted:
				add(p.Parts)
			default:
				b.WriteString("X")
			}
		}
	}
	add(w.node.Parts)
	return b.String()
}

// ghAPIArgs is a `gh api` command line, taken apart.
type ghAPIArgs struct {
	endpoint *word
	method   string
	fields   []word
	input    bool
	// hostname is --hostname's value: nil when not given, not ok when
	// computed.
	hostname *word
}

func parseGHAPI(args []word) *ghAPIArgs {
	g := &ghAPIArgs{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.ok || !strings.HasPrefix(a.val, "-") {
			if g.endpoint == nil {
				g.endpoint = &args[i]
			}
			continue
		}
		var next *word
		if i+1 < len(args) {
			next = &args[i+1]
		}
		if g.option(a, next) {
			i++
		}
	}
	return g
}

// option records one option, and reports whether it took next as its
// value.
func (g *ghAPIArgs) option(a word, next *word) bool {
	name, inline, hasValue := strings.Cut(a.val, "=")
	value, took := word{val: inline, ok: true, node: a.node}, false
	if !hasValue && next != nil {
		value, took = *next, true
	}
	switch {
	case name == "-X" || name == "--method":
		g.method = strings.ToUpper(value.val)
	case strings.HasPrefix(a.val, "-X"):
		g.method = strings.ToUpper(a.val[2:])
		return false
	case name == "-f" || name == "-F" || name == "--field" || name == "--raw-field":
		g.fields = append(g.fields, value)
	case strings.HasPrefix(a.val, "-f") || strings.HasPrefix(a.val, "-F"):
		// An attached value: -fquery='mutation { ... }'.
		g.fields = append(g.fields, word{val: a.val[2:], ok: true, node: a.node})
		return false
	case name == "--hostname":
		g.hostname = &value
	case slices.Contains(ghAPIValueOptions, name):
		g.input = g.input || name == "--input"
	default:
		return false
	}
	return took
}

// httpClient flags a curl (or similar) aimed at a merge endpoint, or
// carrying a GraphQL merge mutation.
func (s *scan) httpClient(name string, args []word) {
	// Every one: a client can be given several URLs, each a merge.
	for _, a := range args {
		text := a.text()
		switch {
		case restMerge.MatchString(strings.SplitN(text, "#", 2)[0]):
			s.findPR(KindAPIMerge, name+" to a merge endpoint", s.urlTarget(text))
		case graphQLMerge.MatchString(text):
			s.findPR(KindAPIMerge, name+" to a merge endpoint", graphQLTarget)
		}
	}
}
