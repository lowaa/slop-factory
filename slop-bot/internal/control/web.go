package control

import (
	"net/http"
	"time"

	kitrpc "github.com/lowaa/go-server-kit/web/rpc"
)

// WebOptions are a Web's inputs.
type WebOptions struct {
	// Procedures are the calls it serves. No other can be made through it.
	Procedures []string
	// Authenticator admits the page's calls. The request's principal is who
	// they are from (WithPrincipal).
	Authenticator kitrpc.Authenticator
	// StreamWrite is how long a stream's reader may take to take a message.
	StreamWrite time.Duration
}

// Web serves some of a Server's calls to a web page, on the page's own
// listener. The page is built with the daemon, so unlike the CLI it isn't
// asked for its API version.
type Web struct {
	http.Handler
	rpcs *kitrpc.Server
}

// Web serves o's calls, which must all be registered by then.
func (s *Server) Web(o *WebOptions) *Web {
	mux := http.NewServeMux()
	w := &Web{Handler: mux, rpcs: s.newRPCs(o.Authenticator, func(b *binding) *kitrpc.Limits {
		l := b.limits
		if b.info.Stream {
			l.Write = o.StreamWrite
		}
		return &l
	})}
	for _, p := range o.Procedures {
		b := s.bindings[p]
		if b == nil {
			panic("control: " + p + " isn't served")
		}
		b.register(w.rpcs)
	}
	if err := w.rpcs.Mount(&callMux{s: s, mux: mux}); err != nil {
		panic("control: " + err.Error())
	}
	return w
}

// EndStreams ends the streams that are open, which a listener's shutdown
// would otherwise wait for.
func (w *Web) EndStreams() { w.rpcs.EndStreams() }
