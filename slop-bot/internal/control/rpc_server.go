package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"connectrpc.com/connect"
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
var rpcErrors = connect.NewErrorWriter()

// isRPC reports whether r calls an RPC, served or not.
func isRPC(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/slopbot.") }

// binding is a route's RPC as the server serves it.
type binding struct {
	method *rpc.Method
	desc   protoreflect.MethodDescriptor
	who    api.Who
	// wire is nil for a download, whose handler makes its own messages.
	wire    *wire.Route
	maxBody int64
}

// bind checks a route's RPC against the schema and its Go types. Anything
// wrong is a programming error, found as the daemon starts: a method that
// doesn't say who may call it, or a field on one side only.
func (s *Server) bind(m *rpc.Method, shape *wire.Shape, maxBody int64) *binding {
	if m == nil {
		panic("control: a route with no RPC")
	}
	desc, err := rpc.Describe(m)
	if err != nil {
		panic("control: " + err.Error())
	}
	b := &binding{method: m, desc: desc, maxBody: maxBody}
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
	http *http.ResponseController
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

// unknownFields refuses a message with a field this build doesn't have. A
// field it dropped could be the one that mattered (a flag that narrows what
// the call does), so a newer CLI's request is refused, not half-read.
func (c *servedCall) unknownFields(m proto.Message) error {
	if in := wire.UnknownField(m); in != "" {
		return c.unreadable(fmt.Errorf("%s has a field this daemon doesn't know", in))
	}
	return nil
}

func (b *binding) bodyLimit() int {
	if b.maxBody > 0 {
		return int(b.maxBody)
	}
	return maxBody
}

func (s *Server) options(b *binding) []connect.HandlerOption {
	return []connect.HandlerOption{
		connect.WithSchema(b.desc),
		connect.WithInterceptors(&policy{s}),
		connect.WithReadMaxBytes(b.bodyLimit()),
		// The other end is on this machine: compressing costs each call more
		// than it saves.
		connect.WithCompression("gzip", nil, nil),
	}
}

func (s *Server) serveRPC(info RouteInfo, h http.Handler) {
	s.routesMu.Lock()
	s.routes = append(s.routes, info)
	s.routesMu.Unlock()
	s.mux.HandleFunc("POST "+info.Procedure, func(w http.ResponseWriter, r *http.Request) {
		call := &servedCall{Request: s.request(r, info.Procedure), info: &info, http: http.NewResponseController(w)}
		w.Header().Set(RequestIDHeader, call.ID)
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), rpcCallKey{}, call)))
	})
}

// policy is every RPC's interceptor: it holds a call to the caller option in
// its method's schema before the handler runs, and answers errors with their
// codes.
type policy struct{ s *Server }

func (p *policy) admit(ctx context.Context, spec connect.Spec, h http.Header) error {
	md, ok := spec.Schema.(protoreflect.MethodDescriptor)
	if !ok {
		return fmt.Errorf("control: %s is served without its schema", spec.Procedure)
	}
	who, err := whoMayCall(md)
	if err != nil {
		return err
	}
	call := callFrom(ctx)
	return p.s.admit(call.Request, h, who, call.info.Unversioned)
}

func (p *policy) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if err := p.admit(ctx, req.Spec(), req.Header()); err != nil {
			return nil, p.refuse(ctx, err)
		}
		res, err := next(ctx, req)
		if err != nil {
			return nil, p.refuse(ctx, err)
		}
		return res, nil
	}
}

func (p *policy) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if err := p.admit(ctx, conn.Spec(), conn.RequestHeader()); err != nil {
			return p.refuse(ctx, err)
		}
		if err := next(ctx, conn); err != nil {
			return p.refuse(ctx, err)
		}
		return nil
	}
}

func (p *policy) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// refuse is err as the client is told it. A begun stream's end is already.
func (p *policy) refuse(ctx context.Context, err error) error {
	if ended, ok := err.(*streamEnded); ok {
		return ended.err
	}
	call := callFrom(ctx)
	if unreadable := (*rpc.UnreadableError)(nil); errors.As(err, &unreadable) {
		err = call.unreadable(unreadable)
	}
	ec, msg := p.s.refusal(call.Request, err)
	return rpcError(ec, msg, call.ID)
}

func rpcError(ec *ErrorCode, message, requestID string) *connect.Error {
	out := connect.NewError(connectCode(ec), errors.New(message))
	if d, err := connect.NewErrorDetail(&pb.ErrorDetail{Code: ec.Code, RequestId: requestID}); err == nil {
		out.AddDetail(d)
	}
	return out
}

func handleRPC[In, Out any](s *Server, info RouteInfo, b *binding, h Handler[In, Out]) {
	s.serveRPC(info, b.method.HandleUnary(func(ctx context.Context, m proto.Message) (proto.Message, error) {
		r, in, err := readCall[In](ctx, b, m)
		if err != nil {
			return nil, err
		}
		out, err := h(r, in)
		if err != nil {
			return nil, err
		}
		return b.answer(out)
	}, s.options(b)...))
}

func readCall[In any](ctx context.Context, b *binding, m proto.Message) (*Request, *In, error) {
	call := callFrom(ctx)
	if err := call.unknownFields(m); err != nil {
		return nil, nil, err
	}
	in := new(In)
	r := b.wire.DecodeRequest(m, in)
	return call.request(ctx, r.Params, r.Query), in, nil
}

// streamEnded is how a stream that had begun ended, when not by finishing.
type streamEnded struct{ err *connect.Error }

func (e *streamEnded) Error() string { return e.err.Error() }

func handleRPCStream[In, Out any](s *Server, info RouteInfo, b *binding, h StreamHandler[In, Out]) {
	s.serveRPC(info, b.method.HandleServerStream(func(ctx context.Context, m proto.Message, send func(proto.Message) error) error {
		r, in, err := readCall[In](ctx, b, m)
		if err != nil {
			return err
		}
		out := &Stream[Out]{to: &sink{b: b, out: send}}
		err = h(r, in, out)
		switch {
		case err != nil && !out.started:
			return err
		case err != nil || ctx.Err() != nil:
			return s.lost(ctx, r, err)
		}
		return out.start()
	}, s.options(b)...))
}

// lost is how a stream that has begun ends when it isn't finished, so that a
// client still there knows to resume it.
func (s *Server) lost(ctx context.Context, r *Request, err error) error {
	if ctx.Err() != nil {
		// The client went, or the daemon is stopping.
		return &streamEnded{connect.NewError(connect.CodeUnavailable, errors.New("the daemon ended the stream before it finished"))}
	}
	s.streamFailed(r, err)
	return &streamEnded{connect.NewError(connect.CodeInternal, errors.New("the stream failed: the daemon's log has the detail under request "+r.ID))}
}

// sink writes a stream as its RPC's messages, each sent on at once.
type sink struct {
	b   *binding
	out func(proto.Message) error
}

func (s *sink) open() error {
	m := s.b.method.NewResponse()
	s.b.wire.Open(m)
	return s.out(m)
}

func (s *sink) send(v any) error {
	m, err := s.b.answer(v)
	if err != nil {
		return err
	}
	return s.out(m)
}

// unreadable is a request the daemon can't read: version skew from a CLI of
// another build, else the caller's mistake.
func (r *Request) unreadable(err error) error {
	if cli := clientVersion(r.Context()); cli != "" && cli != r.daemonVersion {
		return skewError(cli, r.daemonVersion, err)
	}
	return fmt.Errorf("%w: %v", ErrBadRequest, err)
}
