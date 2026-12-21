package api

import (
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
// stream.
//
// The RPC's request has a field for each of In's, by its JSON name, and one
// for each name in Query. The fields before those are what the call acts on,
// which control.Params gives in the same order.
type Route[In, Out any] struct {
	RPC *rpc.Method
	// Query are the names control.Query may give the call.
	Query []string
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

// None is the body of a route that takes none.
type None struct{}

// OK answers a route that has nothing else to say.
type OK struct {
	OK bool `json:"ok"`
}
