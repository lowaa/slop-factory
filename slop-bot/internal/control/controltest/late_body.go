// Package controltest holds what tests of the control socket's two sides share.
package controltest

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// LateBody serves a handler to clients whose request bodies always arrive
// late: a client's first write past its headers is held until the server
// either waits for it or has hung up, and the client reads nothing until that
// write is over. So a server that answers and closes without the body fails
// the client's write every time, rather than when the scheduler has it so.
// A request without a body goes as it would anyway. It is for HTTP/1.
type LateBody struct {
	net.Listener
	// mu keeps the order connections are dialled in the order of dialled.
	mu      sync.Mutex
	dialled chan *lateCall
}

// ServeLateBodies serves h on a socket at path, until the test ends.
func ServeLateBodies(t testing.TB, path string, h http.Handler) *LateBody {
	t.Helper()
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	b := &LateBody{Listener: l, dialled: make(chan *lateCall, 1)}
	srv := &http.Server{Handler: h} // #nosec G112 -- its only clients are the test's
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(b)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-served
	})
	return b
}

// Dial is an http.Transport's DialContext.
func (b *LateBody) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", b.Addr().String())
	if err != nil {
		return nil, err
	}
	call := &lateCall{serverReady: make(chan struct{}), bodyTried: make(chan struct{})}
	b.dialled <- call
	return &lateClient{Conn: c, call: call}, nil
}

// Accept implements net.Listener.
func (b *LateBody) Accept() (net.Conn, error) {
	c, err := b.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &lateServer{Conn: c, call: <-b.dialled}, nil
}

// lateCall is what the two ends of a connection tell each other.
type lateCall struct {
	// serverReady is closed once the server waits for the body or hangs up.
	serverReady chan struct{}
	readyOnce   sync.Once
	// bodyTried is closed once the client's first write of the body is over,
	// or the client hangs up.
	bodyTried chan struct{}
	triedOnce sync.Once
}

func (c *lateCall) ready() { c.readyOnce.Do(func() { close(c.serverReady) }) }
func (c *lateCall) tried() { c.triedOnce.Do(func() { close(c.bodyTried) }) }

// headers notes when a request's headers have gone by.
type headers struct {
	last []byte
	over bool
}

var headersEnd = []byte("\r\n\r\n")

func (h *headers) pass(p []byte) {
	if h.over {
		return
	}
	h.last = append(h.last, p...)
	h.over = bytes.Contains(h.last, headersEnd)
}

// bodiless reports whether the headers that went by say no body follows.
func (h *headers) bodiless() bool {
	r, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(h.last)))
	return err == nil && r.ContentLength == 0
}

type lateClient struct {
	net.Conn
	call *lateCall
	sent headers
}

func (c *lateClient) Write(p []byte) (int, error) {
	if !c.sent.over {
		c.sent.pass(p)
		if c.sent.over && c.sent.bodiless() {
			defer c.call.tried()
		}
		return c.Conn.Write(p)
	}
	<-c.call.serverReady
	defer c.call.tried()
	return c.Conn.Write(p)
}

func (c *lateClient) Read(p []byte) (int, error) {
	<-c.call.bodyTried
	return c.Conn.Read(p)
}

func (c *lateClient) Close() error {
	c.call.tried()
	return c.Conn.Close()
}

type lateServer struct {
	net.Conn
	call *lateCall
	got  headers
}

func (c *lateServer) Read(p []byte) (int, error) {
	if c.got.over {
		c.call.ready()
	}
	n, err := c.Conn.Read(p)
	c.got.pass(p[:n])
	return n, err
}

func (c *lateServer) Close() error {
	err := c.Conn.Close()
	c.call.ready()
	return err
}
