package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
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

// APIError is a non-2xx answer from the daemon. It unwraps to the sentinel
// its code stands for, so errors.Is works as it would in the daemon.
type APIError struct {
	Status    int
	Code      string
	Message   string
	RequestID string
	err       error
}

func (e *APIError) Error() string { return e.Message }

func (e *APIError) Unwrap() error { return e.err }

// CallOption fills in a call's path and query.
type CallOption func(*callSpec)

type callSpec struct {
	params []string
	query  url.Values
}

// Params are the route's path parameters, in the pattern's order.
func Params(p ...string) CallOption { return func(s *callSpec) { s.params = p } }

// Query is the call's query string.
func Query(q url.Values) CallOption { return func(s *callSpec) { s.query = q } }

func target[In, Out any](route api.Route[In, Out], opts []CallOption) string {
	var s callSpec
	for _, o := range opts {
		o(&s)
	}
	path := route.Path(s.params...)
	if len(s.query) > 0 {
		path += "?" + s.query.Encode()
	}
	return path
}

// Call sends in (nil for none) to route and decodes its answer.
func Call[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts ...CallOption) (*Out, error) {
	if route.Stream {
		panic("control: " + route.String() + " is a stream: OpenStream calls it")
	}
	timeout := c.timeout
	if route.Timeout > 0 {
		timeout = route.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := c.send(ctx, route.Method, target(route, opts), bodyOf(in), route.Unversioned)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out := new(Out)
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, c.decodeError(resp, route.String(), err)
	}
	return out, nil
}

// OpenStream opens a streaming route; the caller closes the reader.
func OpenStream[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts ...CallOption) (*StreamReader[Out], error) {
	if !route.Stream {
		panic("control: " + route.String() + " isn't a stream: Call calls it")
	}
	resp, err := c.send(ctx, route.Method, target(route, opts), bodyOf(in), route.Unversioned)
	if err != nil {
		return nil, err
	}
	return newStreamReader[Out](resp, c, route.String()), nil
}

// send makes the request, and refuses an answer from a daemon speaking
// another API version unless the route is answered by every version.
func (c *Client) send(ctx context.Context, method, path string, in any, unversioned bool) (*http.Response, error) {
	var body io.Reader
	upload, binary := in.(*api.Upload)
	if binary {
		body = upload.Body
	} else if in != nil && !isNone(in) {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	// The host is ignored: the transport always dials the socket.
	req, err := http.NewRequestWithContext(ctx, method, "http://slop-bot"+path, body)
	if err != nil {
		return nil, err
	}
	if binary {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Expect", "100-continue")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.version != "" {
		req.Header.Set(VersionHeader, c.version)
	}
	req.Header.Set(APIVersionHeader, strconv.Itoa(c.api))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if daemon := headerAPIVersion(resp.Header); !unversioned && daemon != c.api {
		// Its refusal, or an answer this CLI may misread: either way the
		// versions are what to report.
		_ = resp.Body.Close()
		return nil, c.apiSkew(resp, daemon)
	}
	if resp.StatusCode/100 != 2 {
		defer func() { _ = resp.Body.Close() }()
		return nil, c.apiError(resp)
	}
	return resp, nil
}

func (c *Client) apiSkew(resp *http.Response, daemon int) *APIError {
	err := APISkewError(&APISides{CLI: c.api, Daemon: daemon, CLIBuild: c.version, DaemonBuild: resp.Header.Get(VersionHeader)})
	// Its status is the refusal's, whatever the daemon answered: a
	// follow retrying a 5xx would otherwise retry a skew forever.
	return &APIError{Status: versionSkewCode.Status, Code: versionSkewCode.Code, Message: err.Error(),
		RequestID: resp.Header.Get(RequestIDHeader), err: ErrVersionSkew}
}

// bodyOf is in as send takes it: a nil *In must be no body, not a typed nil
// in an interface.
func bodyOf[In any](in *In) any {
	if in == nil {
		return nil
	}
	return in
}

func isNone(in any) bool {
	_, ok := in.(*api.None)
	return ok
}

func (c *Client) apiError(resp *http.Response) *APIError {
	var eb ErrorBody
	if json.NewDecoder(resp.Body).Decode(&eb) != nil || eb.Error == "" {
		eb = ErrorBody{Error: resp.Status}
	}
	e := &APIError{Status: resp.StatusCode, Code: eb.Code, Message: eb.Error, RequestID: eb.RequestID, err: c.errors.Sentinel(eb.Code)}
	if daemon := c.skewedFrom(resp); daemon != "" && e.err != ErrVersionSkew && (e.Code == "" || e.Code == "no_route" || e.Code == "bad_request") {
		// An older daemon refusing what it can't know is the skew, not the
		// request.
		e.err = skewError(c.version, daemon, errors.New(e.Message))
		e.Message = e.err.Error()
	}
	return e
}

// skewedFrom is the daemon's version when it isn't this client's, or "".
func (c *Client) skewedFrom(resp *http.Response) string {
	daemon := resp.Header.Get(VersionHeader)
	if daemon == "" || c.version == "" || daemon == c.version {
		return ""
	}
	return daemon
}

// decodeError is an answer this client can't read: from a skewed daemon,
// the skew.
func (c *Client) decodeError(resp *http.Response, what string, err error) error {
	if daemon := c.skewedFrom(resp); daemon != "" {
		return skewError(c.version, daemon, err)
	}
	return fmt.Errorf("control: decoding the answer to %s: %w", what, err)
}
