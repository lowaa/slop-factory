package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	kitrpc "github.com/lowaa/go-server-kit/web/rpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// rpcPackage is the schema the daemon serves: the package its RPCs' paths
// begin with.
var rpcPackage = string(pb.File_slopbot_v1_options_proto.Package())

// rpcErrors writes a refusal made before its RPC's handler is reached.
var rpcErrors = connecthttp.NewErrorWriter()

// isRPC reports whether r calls an RPC, served or not.
func isRPC(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/slopbot.") }

// binding is a route's RPC as the server serves it.
type binding struct {
	method *rpc.Method
	desc   protoreflect.MethodDescriptor
	who    api.Who
	// wire is nil for a download, whose handler makes its own messages.
	wire *wire.Route
	info *RouteInfo
	// serve is its handler, for each server that serves it.
	serve connect.ServerFunc
	// limits are the call's own; what they leave zero is the server's.
	limits kitrpc.Limits
}

// bind checks a route's RPC against the schema and its Go types. Anything
// wrong is a programming error, found as the daemon starts: a method that
// doesn't say who may call it, or a field on one side only.
func (s *Server) bind(m *rpc.Method, shape *wire.Shape, limits *kitrpc.Limits) *binding {
	if m == nil {
		panic("control: a route with no RPC")
	}
	desc, err := rpc.Describe(m)
	if err != nil {
		panic("control: " + err.Error())
	}
	b := &binding{method: m, desc: desc, limits: *limits}
	if b.who, err = whoMayCall(desc); err != nil {
		panic(err.Error())
	}
	if shape != nil {
		if b.wire, err = wire.NewRoute(shape); err != nil {
			panic("control: " + m.Procedure() + ": " + err.Error())
		}
	}
	return b
}

// whoMayCall is the schema's caller option on md.
func whoMayCall(md protoreflect.MethodDescriptor) (api.Who, error) {
	switch rpc.CallerOf(md) {
	case pb.Caller_CALLER_ANY:
		return api.Any, nil
	case pb.Caller_CALLER_USER_ONLY:
		return api.UserOnly, nil
	case pb.Caller_CALLER_AGENT_ONLY:
		return api.AgentOnly, nil
	}
	return 0, fmt.Errorf("control: %s doesn't say who may call it: give it the caller option", md.FullName())
}

// shapeOf is what route's request and answer are made of.
func shapeOf[In, Out any](route api.Route[In, Out]) *wire.Shape {
	s := &wire.Shape{Out: reflect.TypeFor[Out](), Query: route.Query, Stream: route.Stream,
		Request:  route.RPC.NewRequest().ProtoReflect().Descriptor(),
		Response: route.RPC.NewResponse().ProtoReflect().Descriptor()}
	switch any(new(In)).(type) {
	case *api.None:
	case *api.Upload:
		s.Request = nil
	default:
		s.In = reflect.TypeFor[In]()
	}
	return s
}

func (b *binding) answer(out any) (proto.Message, error) {
	m := b.method.NewResponse()
	return m, b.wire.EncodeAnswer(out, m)
}

// rpcCallKey is where an RPC's servedCall is in its context.
type rpcCallKey struct{}

// servedCall is one RPC being served, for its interceptor and handler.
type servedCall struct {
	// Request is the call before its message is read, which is all a refusal
	// needs.
	*Request
	info *RouteInfo
}

func callFrom(ctx context.Context) *servedCall {
	return ctx.Value(rpcCallKey{}).(*servedCall)
}

// request is the call as its handler reads it, with ctx, its parameters and its
// query.
func (c *servedCall) request(ctx context.Context, params map[string]string, query url.Values) *Request {
	r := (&http.Request{Method: http.MethodPost, URL: &url.URL{Path: c.info.Procedure, RawQuery: query.Encode()}, Header: http.Header{}}).WithContext(ctx)
	for name, v := range params {
		r.SetPathValue(name, v)
	}
	out := *c.Request
	out.Request = r
	return &out
}

// receive reads the call's next message into m; io.EOF is their end. A field
// this build doesn't have is refused like any message it can't read: one it
// dropped could be the one that mattered (a flag that narrows what the call
// does), so a newer CLI's request is refused, not half-read.
func (c *servedCall) receive(stream connect.ServerStream, m proto.Message) error {
	err := stream.Receive(m)
	switch {
	case err == nil, errors.Is(err, io.EOF):
		return err
	case errors.Is(err, kitrpc.ErrTimeout), errors.Is(err, kitrpc.ErrCanceled):
		// The caller's doing, whatever build it is.
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return c.unreadable(err)
}

const (
	// answerMargin is how much longer than its client a call may take, so
	// that it is the client that gives up, and says so.
	answerMargin = 10 * time.Second
	// pausedReader is how long a stream's reader may take none of it: a
	// person reading `slop-bot events` in a pager, not a fault to cut off.
	pausedReader = 24 * time.Hour
)

// limitsOf are the limits of a call to route.
func limitsOf[In, Out any](route api.Route[In, Out]) *kitrpc.Limits {
	// A transfer's other end reads and writes at its own pace, for as long
	// as the route allows.
	l := &kitrpc.Limits{MaxMessage: int(route.MaxBody), Handle: DefaultTimeout + answerMargin, Read: route.Timeout, Write: route.Timeout}
	if route.Timeout > 0 {
		l.Handle = route.Timeout + answerMargin
	}
	if route.Stream {
		l.Write = pausedReader
	}
	return l
}

// newRPCs is the kit's server, which holds each call to its method's caller
// option and its limits before its handler runs. auth admits its callers.
func (s *Server) newRPCs(auth kitrpc.Authenticator, limits func(*binding) *kitrpc.Limits) *kitrpc.Server {
	may := func(who api.Who) *kitrpc.Rule {
		return kitrpc.Allow(func(ctx context.Context) error {
			call := callFrom(ctx)
			return s.refuse(call, allowed(call.Request, who))
		})
	}
	srv, err := kitrpc.NewServer(&kitrpc.Config{
		Access: kitrpc.NewAccess(pb.E_Caller, map[pb.Caller]*kitrpc.Rule{
			pb.Caller_CALLER_ANY: may(api.Any), pb.Caller_CALLER_USER_ONLY: may(api.UserOnly), pb.Caller_CALLER_AGENT_ONLY: may(api.AgentOnly),
		}),
		Authenticator: auth,
		Logger:        &kitLog{s.logger.Handler()},
		Limits:        kitrpc.Limits{MaxMessage: maxBody},
		LimitsFor:     func(spec connect.Spec) *kitrpc.Limits { return limits(s.bindings[spec.Procedure]) },
		AllowJSON:     true, RefuseUnknownFields: true,
		Interceptors: []connect.ServerInterceptor{func(next connect.ServerFunc) connect.ServerFunc {
			return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
				return s.refuse(callFrom(ctx), next(ctx, spec, stream))
			}
		}},
	})
	if err != nil {
		panic("control: " + err.Error())
	}
	return srv
}

// versionCheck admits a caller that speaks the daemon's API version. Who it
// is, Authenticate has found already, for the routes that aren't RPCs too.
type versionCheck struct{ s *Server }

// Authenticate implements kitrpc.Authenticator.
func (v *versionCheck) Authenticate(ctx context.Context, _ *kitrpc.Call) (context.Context, error) {
	call := callFrom(ctx)
	if err := v.s.speaks(call.Request, call.info.Unversioned); err != nil {
		return nil, v.s.refuse(call, err)
	}
	return ctx, nil
}

// Anonymous implements kitrpc.Authenticator: no method is public.
func (*versionCheck) Anonymous(context.Context, *kitrpc.Call) error { return kitrpc.ErrForbidden }

// answered is an error as its client is told it, once it is in the log.
type answered struct{ told *connect.Error }

func (e *answered) Error() string { return e.told.Error() }
func (e *answered) Unwrap() error { return e.told }

// refuse is err as the client is told it.
func (s *Server) refuse(call *servedCall, err error) error {
	if err == nil {
		return nil
	}
	if done := (*answered)(nil); errors.As(err, &done) {
		return err
	}
	ec, msg := s.refusal(call.Request, err)
	detail := &pb.ErrorDetail{Code: ec.Code, RequestId: call.ID}
	if waiting := (*dependentsError)(nil); errors.As(err, &waiting) {
		detail.Dependents = dependentsToWire(waiting.dependents)
	}
	return &answered{rpcError(detail, ec, msg)}
}

func rpcError(detail *pb.ErrorDetail, ec *ErrorCode, message string) *connect.Error {
	out := connect.NewError(connectCode(ec), message)
	if d, err := connectproto.NewErrorDetail(detail); err == nil {
		out = out.WithDetail(d)
	}
	return out
}

// kitLog leaves out of the kit's log the calls that were answered, a line for
// each of which would drown the rest (every tool an agent uses is one), and
// the refusals that refuse has logged. What is left is the kit's to report: a
// panic, say.
type kitLog struct{ slog.Handler }

func (h *kitLog) Handle(ctx context.Context, r slog.Record) error {
	var err error
	r.Attrs(func(a slog.Attr) bool {
		err, _ = a.Value.Any().(error)
		return err == nil
	})
	if done := (*answered)(nil); errors.As(err, &done) || (err == nil && r.Level <= slog.LevelInfo) {
		return nil
	}
	return h.Handler.Handle(ctx, r)
}

func (h *kitLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &kitLog{h.Handler.WithAttrs(attrs)}
}
func (h *kitLog) WithGroup(name string) slog.Handler { return &kitLog{h.Handler.WithGroup(name)} }

func (s *Server) serveRPC(info RouteInfo, b *binding, h connect.ServerFunc) {
	s.routesMu.Lock()
	s.routes = append(s.routes, info)
	s.routesMu.Unlock()
	b.info = &info
	b.serve = h
	s.bindings[info.Procedure] = b
	b.register(s.rpcs)
}

func (b *binding) register(on *kitrpc.Server) {
	spec := b.method.Spec(streamsOf(b.desc))
	spec.Schema = b.desc
	on.Connect().Register(connect.Method{Spec: spec, Handler: b.serve})
}

func streamsOf(md protoreflect.MethodDescriptor) connect.StreamType {
	switch {
	case md.IsStreamingClient():
		return connect.StreamTypeClient
	case md.IsStreamingServer():
		return connect.StreamTypeServer
	}
	return connect.StreamTypeUnary
}

// mount serves the RPCs, once they are all registered.
func (s *Server) mount() {
	s.mounted.Do(func() {
		if err := s.rpcs.Mount(&callMux{s: s, mux: s.mux}); err != nil {
			panic("control: " + err.Error())
		}
	})
}

// callMux has each RPC begin as a servedCall. Only POST calls one: a method
// the daemon doesn't have is answered as any other path it doesn't.
type callMux struct {
	s   *Server
	mux *http.ServeMux
}

// Handle implements connecthttp.ServeMux.
func (m *callMux) Handle(procedure string, h http.Handler) {
	b := m.s.bindings[procedure]
	if b == nil {
		return // Connect's own answer to a service's unknown methods.
	}
	m.mux.HandleFunc("POST "+procedure, func(w http.ResponseWriter, r *http.Request) {
		call := &servedCall{Request: m.s.request(r, procedure), info: b.info}
		w.Header().Set(RequestIDHeader, call.ID)
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), rpcCallKey{}, call)))
	})
}

func handleRPC[In, Out any](s *Server, info RouteInfo, b *binding, h Handler[In, Out]) {
	s.serveRPC(info, b, func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		r, in, err := readCall[In](ctx, b, stream)
		if err != nil {
			return err
		}
		out, err := h(r, in)
		if err != nil {
			return err
		}
		return b.send(stream, out)
	})
}

func (b *binding) send(stream connect.ServerStream, out any) error {
	m, err := b.answer(out)
	if err != nil {
		return err
	}
	return stream.Send(m)
}

func readCall[In any](ctx context.Context, b *binding, stream connect.ServerStream) (*Request, *In, error) {
	call, m := callFrom(ctx), b.method.NewRequest()
	if err := call.receive(stream, m); err != nil {
		return nil, nil, err
	}
	in := new(In)
	r := b.wire.DecodeRequest(m, in)
	return call.request(ctx, r.Params, r.Query), in, nil
}

func handleRPCStream[In, Out any](s *Server, info RouteInfo, b *binding, h StreamHandler[In, Out]) {
	s.serveRPC(info, b, func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		r, in, err := readCall[In](ctx, b, stream)
		if err != nil {
			return err
		}
		out := &Stream[Out]{to: &sink{b: b, out: stream}}
		err = h(r, in, out)
		switch {
		case err != nil && !out.started:
			return err
		case err != nil || ctx.Err() != nil:
			return s.lost(ctx, r, err)
		}
		return out.start()
	})
}

// lost is how a stream that has begun ends when it isn't finished, so that a
// client still there knows to resume it.
func (s *Server) lost(ctx context.Context, r *Request, err error) error {
	if ctx.Err() != nil {
		// The client went, or the daemon is stopping.
		return &answered{connect.NewError(connect.CodeUnavailable, "the daemon ended the stream before it finished")}
	}
	s.streamFailed(r, err)
	return &answered{connect.NewError(connect.CodeInternal, "the stream failed: the daemon's log has the detail under request "+r.ID)}
}

// sink writes a stream as its RPC's messages, each sent on at once.
type sink struct {
	b   *binding
	out connect.ServerStream
}

func (s *sink) open() error {
	m := s.b.method.NewResponse()
	s.b.wire.Open(m)
	return s.out.Send(m)
}

func (s *sink) send(v any) error { return s.b.send(s.out, v) }

// unreadable is a request the daemon can't read: version skew from a CLI of
// another build, else the caller's mistake.
func (r *Request) unreadable(err error) error {
	if cli := clientVersion(r.Context()); cli != "" && cli != r.daemonVersion {
		return skewError(cli, r.daemonVersion, err)
	}
	return fmt.Errorf("%w: %v", ErrBadRequest, err)
}
