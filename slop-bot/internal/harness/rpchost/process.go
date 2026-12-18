package rpchost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// Process is a harness running in a session of its own, as rpcdriver's
// Process: its stdin is the session's FIFO, its stdout the segments, and
// its signals go through the wrapper.
type Process struct {
	h      *Host
	name   string
	l      layout
	logger *slog.Logger
	// bg runs the exit watcher; cancel ends it.
	bg     context.Context
	cancel context.CancelFunc

	stdin *os.File
	ctl   *os.File
	ctlMu sync.Mutex
	out   *tail

	done     chan struct{}
	doneOnce sync.Once
	code     int

	releaseOnce sync.Once
}

// Dir is the session's directory.
func (p *Process) Dir() string { return p.l.dir }

// Stdin is the harness's stdin. Closing it also drops the wrapper's hold on
// it, so the harness reads EOF once what was written is read.
func (p *Process) Stdin() io.WriteCloser { return stdinEnd{p} }

// Stdout is the harness's output, from where this process was attached; it
// reaches EOF once the harness has exited and it is read to the end.
func (p *Process) Stdout() io.ReadCloser { return p.out }

// Done is closed once the harness has exited.
func (p *Process) Done() <-chan struct{} { return p.done }

// ExitCode waits for the exit: 128+n for death by signal n.
func (p *Process) ExitCode() int { <-p.done; return p.code }

// Stderr is the tail of the harness's stderr, once it has exited.
func (p *Process) Stderr() string { return p.l.stderr() }

// Consumed says the output up to off has been dealt with, so the segments
// before it can go.
func (p *Process) Consumed(off int64) { p.out.Consumed(off) }

// Signal asks the wrapper to send sig to the harness's process group:
// SIGTERM and SIGKILL are what it carries. Once the harness has exited
// there is nothing to signal.
func (p *Process) Signal(sig syscall.Signal) error {
	cmd := ""
	switch sig {
	case syscall.SIGTERM:
		cmd = ctlTerm
	case syscall.SIGKILL:
		cmd = ctlKill
	default:
		return fmt.Errorf("rpchost: can't send %v", sig)
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	return p.command(cmd)
}

// Kill ends the harness and waits for its exit: through the wrapper, and
// if that doesn't bring the exit within KillWait, by ending the session.
func (p *Process) Kill() {
	_ = p.Signal(syscall.SIGKILL)
	select {
	case <-p.done:
		return
	case <-time.After(p.h.opts.KillWait):
	}
	p.logger.Warn("rpchost: the wrapper didn't report the harness killed; ending its session")
	if err := p.h.opts.Sessions.Kill(context.Background(), p.name); err != nil && !isGone(err) {
		p.logger.Warn("rpchost: ending the session", "err", err)
	}
	<-p.done
}

var (
	_ rpcdriver.Process  = (*Process)(nil)
	_ rpcdriver.Detacher = (*Process)(nil)
)

// Release ends what is left of the session once its harness has gone, or
// its start failed: the session (a dead pane, kept for its status) and its
// directory.
func (p *Process) Release() {
	p.releaseOnce.Do(func() {
		p.cancel()
		if err := p.h.opts.Sessions.Kill(context.Background(), p.name); err != nil && !isGone(err) {
			p.logger.Warn("rpchost: removing the session", "err", err)
		}
		p.closeFiles()
		p.removeFiles()
		// And the agent's, once no session has any there.
		_ = os.Remove(filepath.Dir(p.l.dir))
	})
}

// removeFiles removes the session's directory. A wrapper ended just now
// may still be writing its last files there (its stderr, its exit), which
// would make removing the directory fail as it empties: moved aside first,
// the directory is out of the wrapper's reach, whose writes then fail.
func (p *Process) removeFiles() {
	gone := p.l.dir + ".released"
	if err := os.Rename(p.l.dir, gone); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			p.logger.Warn("rpchost: removing the session's files", "err", err)
		}
		return
	}
	if err := os.RemoveAll(gone); err != nil {
		p.logger.Warn("rpchost: removing the session's files", "err", err)
	}
}

// Detach lets go of the session without ending it: the harness runs on,
// its stdin held by the wrapper and its output kept, for Host.Adopt, which
// takes up from h. With no h, there is nothing to take up from: Adopt
// ends the session.
func (p *Process) Detach(h *Handoff) error {
	err := errors.New("rpchost: the session was let go of already")
	p.releaseOnce.Do(func() {
		p.cancel()
		p.closeFiles()
		err = nil
		if h != nil {
			err = p.l.writeHandoff(h)
		}
	})
	return err
}

func (p *Process) closeFiles() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	p.ctlMu.Lock()
	if p.ctl != nil {
		_ = p.ctl.Close()
	}
	p.ctlMu.Unlock()
	if p.out != nil {
		_ = p.out.Close()
	}
}

// command writes one command to the wrapper.
func (p *Process) command(cmd string) error {
	p.ctlMu.Lock()
	defer p.ctlMu.Unlock()
	if p.ctl == nil {
		return errExited
	}
	if _, err := p.ctl.WriteString(cmd + "\n"); err != nil {
		return fmt.Errorf("rpchost: telling %s's wrapper %s: %w", p.name, cmd, err)
	}
	return nil
}

// final says the wrapper has written all the output there will be: it
// records the exit last, and a session gone has no wrapper writing.
func (p *Process) final() bool {
	select {
	case <-p.done:
		return true
	default:
	}
	return p.l.exists(exitFile)
}

// watch marks the exit: the wrapper's record of it, or else the session's
// death or disappearance (a wrapper killed with it, which recorded none).
func (p *Process) watch() {
	host := p.h.opts.Sessions
	for {
		st, err := host.Status(p.bg, p.name)
		switch {
		case p.bg.Err() != nil:
			return
		case isGone(err):
			p.exit(128 + int(syscall.SIGHUP))
			return
		case err != nil:
			// Not evidence the harness has gone: tmux failed to run, say.
			p.logger.Warn("rpchost: reading the session's status", "err", err)
			p.backOff()
			continue
		case st.Dead:
			p.exit(st.ExitStatus)
			return
		}
		if err := host.WaitExit(p.bg, p.name); err != nil && p.bg.Err() == nil {
			p.logger.Warn("rpchost: waiting for the session's exit", "err", err)
			p.backOff()
		}
	}
}

func (p *Process) backOff() {
	select {
	case <-p.bg.Done():
	case <-time.After(time.Second):
	}
}

// exit marks the harness gone: with the status the wrapper recorded, or
// paneStatus when it recorded none.
func (p *Process) exit(paneStatus int) {
	code, ok, err := p.l.exitStatus()
	if err != nil {
		p.logger.Warn("rpchost: reading the exit status", "err", err)
	}
	if !ok {
		code = paneStatus
	}
	p.doneOnce.Do(func() {
		p.code = code
		close(p.done)
	})
}

// stdinEnd is the daemon's end of stdin.
type stdinEnd struct{ p *Process }

// errExited is a write to a harness that had exited before this process
// was attached.
var errExited = errors.New("rpchost: the harness has exited")

func (s stdinEnd) Write(b []byte) (int, error) {
	if s.p.stdin == nil {
		return 0, errExited
	}
	return s.p.stdin.Write(b)
}

// Close closes the daemon's end and drops the wrapper's: the harness reads
// EOF. A wrapper that has gone has no hold to drop.
func (s stdinEnd) Close() error {
	if s.p.stdin == nil {
		return nil
	}
	err := s.p.stdin.Close()
	select {
	case <-s.p.done:
		return err
	default:
	}
	return errors.Join(err, s.p.command(ctlEOF))
}
