package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

// The calls a client makes on the HTTP/JSON routes of a daemon from before
// the RPCs: between upgrade-build replacing the binary and the daemon
// restarting on it, and after a rollback. It goes when legacy_server.go does.

func target[In, Out any](route api.Route[In, Out], opts []CallOption) string {
	s := specOf(opts)
	path := route.Path(s.params...)
	if len(s.query) > 0 {
		path += "?" + s.query.Encode()
	}
	return path
}

func legacyCall[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts []CallOption) (*Out, error) {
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

func legacyOpenStream[In, Out any](ctx context.Context, c *Client, route api.Route[In, Out], in *In, opts []CallOption) (*StreamReader[Out], error) {
	resp, err := c.send(ctx, route.Method, target(route, opts), bodyOf(in), route.Unversioned)
	if err != nil {
		return nil, err
	}
	return &StreamReader[Out]{from: newLineReader[Out](resp, c, route.String())}, nil
}

func legacyDownload(ctx context.Context, c *Client, route api.Route[api.None, api.Download], opts []CallOption) (*api.Download, error) {
	resp, err := c.send(ctx, route.Method, target(route, opts), nil, route.Unversioned)
	if err != nil {
		return nil, err
	}
	return &api.Download{Body: resp.Body, Size: resp.ContentLength, SHA256: resp.Header.Get(digestHeader)}, nil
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
	req, err := http.NewRequestWithContext(ctx, method, rpcHost+path, body)
	if err != nil {
		return nil, err
	}
	if binary {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Expect", "100-continue")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.identify(req.Header)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if daemon := headerAPIVersion(resp.Header); !unversioned && daemon != c.api {
		_ = resp.Body.Close()
		return nil, c.apiSkew(resp, daemon)
	}
	if resp.StatusCode/100 != 2 {
		defer func() { _ = resp.Body.Close() }()
		return nil, c.apiError(resp)
	}
	return resp, nil
}

// bodyOf is in as send takes it: a nil *In must be no body, not a typed nil
// in an interface.
func bodyOf[In any](in *In) any {
	if in == nil {
		return nil
	}
	return in
}

func (c *Client) apiError(resp *http.Response) *APIError {
	var eb ErrorBody
	if json.NewDecoder(resp.Body).Decode(&eb) != nil || eb.Error == "" {
		eb = ErrorBody{Error: resp.Status}
	}
	return c.refused(resp.StatusCode, &eb, resp.Header.Get(VersionHeader))
}

// decodeError is an answer this client can't read: from a skewed daemon,
// the skew.
func (c *Client) decodeError(resp *http.Response, what string, err error) error {
	if daemon := resp.Header.Get(VersionHeader); c.skewed(daemon) {
		return skewError(c.version, daemon, err)
	}
	return fmt.Errorf("control: decoding the answer to %s: %w", what, err)
}

// lineReader reads a stream of newline-delimited JSON.
type lineReader[T any] struct {
	resp *http.Response
	sc   *bufio.Scanner
	c    *Client
	what string
}

func newLineReader[T any](resp *http.Response, c *Client, what string) *lineReader[T] {
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), MaxStreamLine)
	return &lineReader[T]{resp: resp, sc: sc, c: c, what: what}
}

func (s *lineReader[T]) next() (*T, []byte, error) {
	if !s.sc.Scan() {
		err := s.sc.Err()
		// The trailer is read with the body's end, and only a daemon that
		// finished the stream on purpose sets it.
		if err == nil && s.resp.Trailer.Get(StreamEndTrailer) != "" {
			return nil, nil, io.EOF
		}
		if err == nil {
			err = errors.New("it ended unfinished")
		}
		return nil, nil, fmt.Errorf("%w: %v", ErrStreamLost, err)
	}
	v := new(T)
	if err := json.Unmarshal(s.sc.Bytes(), v); err != nil {
		return nil, nil, s.c.decodeError(s.resp, s.what, err)
	}
	return v, s.sc.Bytes(), nil
}

func (s *lineReader[T]) close() error { return s.resp.Body.Close() }
