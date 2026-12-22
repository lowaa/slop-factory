package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
)

// Who may call a route, as its RPC's caller option says. The server refuses anyone else before the handler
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

// Route is one API call, declared once for the daemon and the CLI: In is
// its request (None for none) and Out its answer, or one item of it on a
// stream. RPC is how it is called. Method, Pattern and Status are the
// HTTP/JSON route it was before that, which the daemon still serves for a CLI
// from before (docs/development.md, "The API version").
//
// The RPC's request has a field for each of In's, by its JSON name, each of
// the Pattern's {wildcards} and each name in Query.
type Route[In, Out any] struct {
	RPC     *rpc.Method
	Method  string
	Pattern string
	// Query are the names control.Query may give the call.
	Query []string
	// Status is the success status; 0 is 200.
	Status int
	// MaxBody overrides the default request body bound for a route whose
	// request is larger than a hook, such as an image sent base64 in JSON.
	MaxBody int64
	// Stream: the answer is Out values for as long as the daemon keeps it
	// open.
	Stream bool
	// Timeout replaces the client's default bound on a call that waits on
	// an agent: a hand-back resumes one, and a start may take minutes.
	Timeout time.Duration
	// Unversioned is answered whatever API version the caller speaks: only
	// health, which a CLI reads to learn the daemon's version.
	Unversioned bool
}

func (r Route[In, Out]) String() string { return r.Method + " " + r.Pattern }

// Wildcards are the names of the pattern's {wildcards}, in order.
func (r Route[In, Out]) Wildcards() []string {
	var names []string
	for _, part := range strings.Split(r.Pattern, "/") {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			names = append(names, part[1:len(part)-1])
		}
	}
	return names
}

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
