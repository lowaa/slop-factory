package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/api/gen/slopbot/v1"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/rpc"
	"github.com/lowaa/slop-factory/slop-bot/internal/api/wire"
)

// DefaultTimeout bounds a call that isn't a stream, unless its route says
// otherwise: the daemon answers from memory and its databases, and a call
// that hangs past this is a daemon that won't answer.
const DefaultTimeout = 30 * time.Second

// Client is the CLI's side of the control socket.
type Client struct {
	http    *http.Client
	socket  string
	token   string
	errors  *Errors
	version string
	api     int
	timeout time.Duration
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithErrors maps the daemon's error codes back to errs' sentinels.
func WithErrors(errs *Errors) ClientOption { return func(c *Client) { c.errors = errs } }

// WithVersion is the CLI's build, told to the daemon.
func WithVersion(v string) ClientOption { return func(c *Client) { c.version = v } }

// NewClient talks to the daemon at socket. token is the agent token, or ""
// for the user.
func NewClient(socket, token string, opts ...ClientOption) *Client {
	c := &Client{
		http:   &http.Client{Transport: &http.Transport{DialContext: Dialer(socket), ExpectContinueTimeout: time.Second}},
		socket: socket, token: token, errors: NewErrors(), api: api.Version, timeout: DefaultTimeout,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// APIError is the daemon refusing a call, or failing it. It unwraps to the sentinel
// its code stands for, so errors.Is works as it would in the daemon.
type APIError struct {
	Status    int
	Code      string
	Message   string
	RequestID string
	// Dependents is what a refused cancellation needs a decision about.
	Dependents *api.CancelDependents
	err        error
}

func (e *APIError) Error() string { return e.Message }

func (e *APIError) Unwrap() error { return e.err }

// Body is the refusal as it is printed for a script.
func (e *APIError) Body() *ErrorBody {
	return &ErrorBody{Error: e.Message, Code: e.Code, RequestID: e.RequestID, Dependents: e.Dependents}
}

// CallOption fills in a call's parameters and query.
type CallOption func(*callSpec)

func specOf(opts []CallOption) *callSpec {
	var s callSpec
	for _, o := range opts {
		o(&s)
	}
	return &s
}

type callSpec struct {
	params []string
	query  url.Values
}

// Params say what the call acts on, in the order its request declares them.
func Params(p ...string) CallOption { return func(s *callSpec) { s.params = p } }

// Query is the call's query string.
func Query(q url.Values) CallOption { return func(s *callSpec) { s.query = q } }

// Call sends in (nil for none) to route and returns its answer.
func Call[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts ...CallOption) (*Out, error) {
	if route.Stream {
		panic("control: " + route.RPC.Procedure() + " is a stream: OpenStream calls it")
	}
	timeout := c.timeout
	if route.Timeout > 0 {
		timeout = route.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	call, w := c.rpc(route.RPC, route.Unversioned), wireOf(route)
	var answer proto.Message
	var err error
	if body, ok := any(in).(*api.Upload); ok {
		answer, err = upload(ctx, call, specOf(opts).query, body)
	} else {
		var m proto.Message
		if m, err = encodeCall(w, route, in, opts); err != nil {
			return nil, err
		}
		answer = route.RPC.NewResponse()
		err = call.client(0).CallUnary(ctx, route.RPC.Spec(connect.StreamTypeUnary), m, answer)
	}
	if err != nil {
		return nil, call.failure(err)
	}
	out := new(Out)
	w.DecodeAnswer(answer, out)
	return out, nil
}

// OpenStream opens a streaming route; the caller closes the reader.
func OpenStream[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts ...CallOption) (*StreamReader[Out], error) {
	if !route.Stream {
		panic("control: " + route.RPC.Procedure() + " isn't a stream: Call calls it")
	}
	call, w := c.rpc(route.RPC, route.Unversioned), wireOf(route)
	m, err := encodeCall(w, route, in, opts)
	if err != nil {
		return nil, err
	}
	// The first message says the stream is open: a refusal comes in its
	// place.
	stream, first, err := call.open(ctx, maxStreamItem, m)
	switch {
	case err != nil:
		return nil, call.failure(err)
	case !w.Opened(first):
		_ = stream.Close()
		return nil, fmt.Errorf("control: %s began with something other than its opening", route.RPC.Procedure())
	}
	return &StreamReader[Out]{stream: stream, method: route.RPC, w: w}, nil
}

// wires are the clients' mappings, each route's built at its first call.
var wires sync.Map

type wireKey struct {
	procedure string
	in, out   reflect.Type
}

// wireOf is route's mapping. One that can't be made is a programming error,
// which the daemon would have met too as it started.
func wireOf[In, Out any](route api.Route[In, Out]) *wire.Route {
	key := wireKey{route.RPC.Procedure(), reflect.TypeFor[In](), reflect.TypeFor[Out]()}
	if w, ok := wires.Load(key); ok {
		return w.(*wire.Route)
	}
	w, err := wire.NewRoute(shapeOf(route))
	if err != nil {
		panic("control: " + key.procedure + ": " + err.Error())
	}
	wires.Store(key, w)
	return w
}

func encodeCall[In, Out any](w *wire.Route, route api.Route[In, Out], in *In, opts []CallOption) (proto.Message, error) {
	spec, m := specOf(opts), route.RPC.NewRequest()
	var body any
	if in != nil && !isNone(in) {
		body = in
	}
	err := w.EncodeRequest(spec.params, spec.query, body, m)
	if errors.Is(err, wire.ErrValue) {
		return nil, badCall("%v", err)
	}
	return m, err
}

// badCall refuses, as the daemon would, a call that can't be put as its
// request.
func badCall(format string, args ...any) *APIError {
	return &APIError{Status: http.StatusBadRequest, Code: "bad_request", err: ErrBadRequest,
		Message: ErrBadRequest.Error() + ": " + fmt.Sprintf(format, args...)}
}

// rpcCall is one RPC a client makes: the transport it goes over, which speaks
// for the client and checks which daemon answered.
type rpcCall struct {
	c           *Client
	method      *rpc.Method
	unversioned bool
	// build is the daemon's, once it has answered.
	build string
}

func (c *Client) rpc(m *rpc.Method, unversioned bool) *rpcCall {
	return &rpcCall{c: c, method: m, unversioned: unversioned}
}

// client calls the daemon, taking no message over readMax bytes; 0 is any
// size. It asks for no compression: both ends are on this machine.
func (r *rpcCall) client(readMax int) *connect.Client {
	return connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: r}, rpcHost,
		connecthttp.WithCompressors(), connecthttp.WithReadMaxBytes(readMax)))
}

// open calls the method, a server stream, and reads its first message.
func (r *rpcCall) open(ctx context.Context, readMax int, in proto.Message) (connect.ClientStream, proto.Message, error) {
	stream, err := r.client(readMax).CallServerStream(ctx, r.method.Spec(connect.StreamTypeServer), in)
	if err != nil {
		return nil, nil, err
	}
	first := r.method.NewResponse()
	if err := stream.Receive(first); err != nil {
		_ = stream.Close()
		if errors.Is(err, io.EOF) {
			err = &CutOffError{Err: io.ErrUnexpectedEOF}
		}
		return nil, nil, err
	}
	return stream, first, nil
}

// rpcHost is ignored: the transport always dials the socket.
const rpcHost = "http://slop-bot"

// RoundTrip implements http.RoundTripper.
func (r *rpcCall) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	r.c.identify(req.Header)
	// The client gives up by closing the connection, which ends the daemon's
	// side too. Told the deadline as well, the daemon could reach it first
	// and answer a call that timed out as one that failed.
	req.Header.Del("Connect-Timeout-Ms")
	resp, err := r.c.http.Transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if daemon := headerAPIVersion(resp.Header); !r.unversioned && daemon != r.c.api {
		// Its refusal, or an answer this CLI may misread: either way the
		// versions are what to report.
		_ = resp.Body.Close()
		return nil, r.c.apiSkew(resp, daemon)
	}
	if resp.Header.Get(RPCHeader) == "" {
		_ = resp.Body.Close()
		return nil, r.c.noRPCs(resp)
	}
	r.build = resp.Header.Get(VersionHeader)
	return resp, nil
}

// identify says who is calling, and with what.
func (c *Client) identify(h http.Header) {
	if c.token != "" {
		h.Set("Authorization", "Bearer "+c.token)
	}
	if c.version != "" {
		h.Set(VersionHeader, c.version)
	}
	h.Set(APIVersionHeader, strconv.Itoa(c.api))
}

// failure is err as callers match it: the daemon's answer as an APIError, and
// anything else as it was before Connect wrapped it.
func (r *rpcCall) failure(err error) error {
	var known *APIError
	var ce *connect.Error
	switch {
	case errors.As(err, &known):
		return known
	case !errors.As(err, &ce):
		return err
	case ce.Unwrap() != nil:
		return cutOff(ce.Unwrap())
	}
	body := ErrorBody{Error: ce.Message()}
	for _, d := range ce.Details() {
		if v, err := connectproto.UnmarshalErrorDetail(d); err == nil {
			if detail, ok := v.(*pb.ErrorDetail); ok {
				body.Code, body.RequestID = detail.GetCode(), detail.GetRequestId()
				body.Dependents = dependentsFromWire(detail.GetDependents())
			}
		}
	}
	if body.Code == "" {
		// Connect refused the message before the daemon saw it.
		switch ce.Code() {
		case connect.CodeInvalidArgument, connect.CodeResourceExhausted:
			body.Code = "bad_request"
		}
	}
	return r.c.refused(r.c.errors.status(body.Code, ce.Code()), &body, r.build)
}

// CutOffError is an answer the connection ended partway through: the daemon
// stopping as it answered.
type CutOffError struct{ Err error }

func (e *CutOffError) Error() string {
	return fmt.Sprintf("the daemon stopped partway through its answer: %v", e.Err)
}

func (e *CutOffError) Unwrap() error { return e.Err }

// cutOff is err, as a CutOffError when it is the connection ending. Connect
// reads an answer's body after the round trip, so a cut there is the bare
// read error, not the *url.Error a cut before it would be.
func cutOff(err error) error {
	for _, cut := range []error{io.ErrUnexpectedEOF, io.EOF, syscall.ECONNRESET, syscall.EPIPE} {
		if errors.Is(err, cut) {
			return &CutOffError{Err: err}
		}
	}
	return err
}

func (c *Client) apiSkew(resp *http.Response, daemon int) *APIError {
	return skewRefusal(resp, APISkewError(&APISides{CLI: c.api, Daemon: daemon, CLIBuild: c.version, DaemonBuild: resp.Header.Get(VersionHeader)}))
}

// noRPCs is a daemon from before the RPCs, whatever API version it speaks.
func (c *Client) noRPCs(resp *http.Response) *APIError {
	return skewRefusal(resp, fmt.Errorf("%w: the daemon has no RPCs (it predates them), and this CLI calls nothing else%s; %s",
		ErrVersionSkew, describeBuilds(resp.Header.Get(VersionHeader), c.version), RestartHint))
}

func skewRefusal(resp *http.Response, err error) *APIError {
	// Its status is the refusal's, whatever the daemon answered: a
	// follow retrying a 5xx would otherwise retry a skew forever.
	return &APIError{Status: versionSkewCode.Status, Code: versionSkewCode.Code, Message: err.Error(),
		RequestID: resp.Header.Get(RequestIDHeader), err: ErrVersionSkew}
}

func isNone(in any) bool {
	_, ok := in.(*api.None)
	return ok
}

// refused is an answer from a daemon of the given build that isn't the
// call's.
func (c *Client) refused(status int, eb *ErrorBody, build string) *APIError {
	e := &APIError{Status: status, Code: eb.Code, Message: eb.Error, RequestID: eb.RequestID, Dependents: eb.Dependents, err: c.errors.Sentinel(eb.Code)}
	if c.skewed(build) && e.err != ErrVersionSkew && (e.Code == "" || e.Code == "no_route" || e.Code == "bad_request") {
		// An older daemon refusing what it can't know is the skew, not the
		// request.
		e.err = skewError(c.version, build, errors.New(e.Message))
		e.Message = e.err.Error()
	}
	return e
}

// skewed reports whether a daemon of the given build isn't this client's.
func (c *Client) skewed(build string) bool {
	return build != "" && c.version != "" && build != c.version
}
