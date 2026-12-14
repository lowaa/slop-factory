package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Who may call a route. The server refuses anyone else before the handler
// runs; the domain rules behind it still check, as defence in depth.
type Who int

const (
	// Any is the user or an agent: the handler's rules decide what each may
	// do.
	Any Who = iota
	// UserOnly refuses an agent's token.
	UserOnly
	// AgentOnly refuses the user: the route acts on the calling agent.
	AgentOnly
)

// Route is one API route, declared once for the daemon and the CLI: In is
// its request body (None for none) and Out its answer, or one line of it on
// a stream.
type Route[In, Out any] struct {
	Method  string
	Pattern string
	Who     Who
	// Status is the success status; 0 is 200.
	Status int
	// Stream: the answer is newline-delimited Out values for as long as the
	// daemon keeps it open.
	Stream bool
	// Timeout replaces the client's default bound on a call that waits on
	// an agent: a hand-back resumes one, and a start may take minutes.
	Timeout time.Duration
	// Unversioned is answered whatever API version the caller speaks: only
	// health, which a CLI reads to learn the daemon's version.
	Unversioned bool
}

func (r Route[In, Out]) String() string { return r.Method + " " + r.Pattern }

// Path is the route's pattern with its {wildcards} filled in, in order,
// each escaped. A count that doesn't match the pattern's is a programming
// error.
func (r Route[In, Out]) Path(params ...string) string {
	var b strings.Builder
	rest := r.Pattern
	n := 0
	for {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			b.WriteString(rest)
			break
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			panic(fmt.Sprintf("api: unclosed wildcard in %s", r.Pattern))
		}
		if n >= len(params) {
			panic(fmt.Sprintf("api: %s needs more than %d parameters", r.Pattern, len(params)))
		}
		b.WriteString(rest[:open])
		b.WriteString(url.PathEscape(params[n]))
		n++
		rest = rest[open+end+1:]
	}
	if n != len(params) {
		panic(fmt.Sprintf("api: %s takes %d parameters, given %d", r.Pattern, n, len(params)))
	}
	return b.String()
}

// None is the body of a route that takes none.
type None struct{}

// OK answers a route that has nothing else to say.
type OK struct {
	OK bool `json:"ok"`
}
