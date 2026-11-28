//go:build linux || darwin

package control

import (
	"context"
	"net"
)

// peerCred is who is at the other end of a connection, from the kernel, so
// the peer can't fake it.
type peerCred struct{ uid, pid int }

func peerOf(c *net.UnixConn) (peerCred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return peerCred{uid: -1}, err
	}
	cred, sockErr := peerCred{uid: -1}, error(nil)
	if err := raw.Control(func(fd uintptr) { cred, sockErr = socketPeer(int(fd)) }); err != nil {
		return peerCred{uid: -1}, err
	}
	return cred, sockErr
}

// peerConn is an accepted connection and the process that connected.
type peerConn struct {
	net.Conn
	pid int
}

type peerPIDKey struct{}

// withPeer is the server's ConnContext: it puts the connecting process's
// pid in each of its requests' contexts.
func withPeer(ctx context.Context, c net.Conn) context.Context {
	if pc, ok := c.(*peerConn); ok {
		return context.WithValue(ctx, peerPIDKey{}, pc.pid)
	}
	return ctx
}

// PeerPID is the pid of the process that made the request, as the kernel
// saw it connect; 0 if unknown.
func PeerPID(ctx context.Context) int {
	pid, _ := ctx.Value(peerPIDKey{}).(int)
	return pid
}
