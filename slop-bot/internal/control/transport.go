// Package control is the channel between the slop-bot CLI and its daemon:
// HTTP over a unix socket that only the user's own uid may connect to, and
// the auth that tells the user apart from the agents.
package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Listener accepts connections on the control socket from the daemon's own
// uid only. The socket's 0700 directory is the first barrier; the peer check
// is the second, for a directory someone loosened.
type Listener struct {
	net.Listener
	path   string
	uid    int
	logger *slog.Logger
	peer   func(*net.UnixConn) (peerCred, error)
	// refused counts dropped connections; only Accept's goroutine uses it.
	refused uint64
}

// Listen creates the socket at path, removing a stale one left by a daemon
// that died. It refuses if a live daemon already answers there.
func Listen(path string, logger *slog.Logger) (*Listener, error) {
	return listen(path, logger, func() {})
}

func listen(path string, logger *slog.Logger, afterBind func()) (*Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("control: creating %s: %w", dir, err)
	}
	// MkdirAll leaves an existing directory's mode alone, and a loosened one
	// would let other users reach the socket.
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- a directory needs its execute bit; 0700 is owner-only
		return nil, fmt.Errorf("control: securing %s: %w", dir, err)
	}
	if err := removeStale(path); err != nil {
		return nil, err
	}
	l, err := bindPrivately(path, afterBind)
	if err != nil {
		return nil, err
	}
	return &Listener{Listener: l, path: path, uid: os.Getuid(), logger: logger, peer: peerOf}, nil
}

// bindPrivately binds the socket in a fresh 0700 directory beside path,
// secures it, then renames it into place: bound at path, it would exist
// with the process's umask until the chmod. A umask around the bind would
// do too, but the umask is the whole process's, and every other goroutine
// creating a file meanwhile would get it.
func bindPrivately(path string, afterBind func()) (net.Listener, error) {
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".bind-")
	if err != nil {
		return nil, fmt.Errorf("control: creating a directory to bind in: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	bound := filepath.Join(tmp, "s")
	l, err := net.Listen("unix", bound)
	if err != nil {
		return nil, fmt.Errorf("control: listening on %s: %w", path, err)
	}
	afterBind()
	if ul, ok := l.(*net.UnixListener); ok {
		// Closing would remove the file at the bound path, which is gone
		// once renamed; Listener.Close removes the one at path.
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(bound, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("control: securing %s: %w", path, err)
	}
	if err := os.Rename(bound, path); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("control: moving the socket to %s: %w", path, err)
	}
	return l, nil
}

func removeStale(path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = c.Close()
		return fmt.Errorf("control: a daemon is already listening on %s", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("control: removing stale socket %s: %w", path, err)
	}
	return nil
}

// Accept returns the next connection from the daemon's uid, dropping any
// other.
func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uc, ok := c.(*net.UnixConn)
		if !ok {
			_ = c.Close()
			continue
		}
		cred, err := l.peer(uc)
		if err != nil || cred.uid != l.uid {
			l.refused++
			// Anyone who can reach the socket can make a refusal at will:
			// logging the 1st, 2nd, 4th, 8th... keeps them from flooding the log.
			if l.refused&(l.refused-1) == 0 {
				l.logger.Warn("control: refused a connection", "peer_uid", cred.uid, "err", err, "refused_so_far", l.refused)
			}
			_ = c.Close()
			continue
		}
		return &peerConn{Conn: c, pid: cred.pid}, nil
	}
}

// Close stops listening and removes the socket file.
func (l *Listener) Close() error {
	err := l.Listener.Close()
	if rmErr := os.Remove(l.path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		err = errors.Join(err, rmErr)
	}
	return err
}

// Dialer connects to the daemon's socket.
func Dialer(path string) func(ctx context.Context, _, _ string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		c, err := d.DialContext(ctx, "unix", path)
		if err != nil {
			return nil, &NotRunningError{Socket: path, Err: err}
		}
		return c, nil
	}
}

// NotRunningError names the socket, so "is the daemon running?" has an
// answer to check, rather than a bare "connection refused".
type NotRunningError struct {
	Socket string
	Err    error
}

func (e *NotRunningError) Error() string {
	return fmt.Sprintf("can't reach the slop-bot daemon at %s (is it running? `slop-bot daemon`): %v", e.Socket, e.Err)
}

func (e *NotRunningError) Unwrap() error { return e.Err }
