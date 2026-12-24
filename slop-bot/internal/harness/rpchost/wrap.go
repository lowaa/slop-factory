package rpchost

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
)

// stderrKeep is how much of the harness's stderr is kept: enough for the
// last error it printed before dying (agentproc keeps as much).
const stderrKeep = 64 << 10

// hangupGrace is how long the harness has to exit after a SIGTERM the
// wrapper forwards for its own hangup, before it is killed.
const hangupGrace = 5 * time.Second

// startFailed is the exit status recorded when the harness can't be
// started at all, as a shell reports a command it can't run.
const startFailed = 127

// WrapOptions configure the wrapper; zero values are the defaults.
type WrapOptions struct {
	// SegmentSize is defaultSegmentSize, but for tests.
	SegmentSize int64
}

// Wrap is `slop-bot rpc-host <dir>`: it runs the harness spec.json in dir
// names, as the session's pane process, until the harness has exited and
// its exit status is recorded. log is where its own failures go (the
// pane), as well as into the stderr file.
func Wrap(dir string, log io.Writer, opts *WrapOptions) int {
	w := &wrapper{l: layout{dir: dir}, log: log, max: opts.SegmentSize}
	if w.max <= 0 {
		w.max = defaultSegmentSize
	}
	return w.run()
}

type wrapper struct {
	l   layout
	log io.Writer
	max int64

	// hold is the wrapper's own read-write end of stdin: while it is open,
	// the FIFO always has a writer, so the copy never reads EOF between
	// daemons. ctlEOF closes it. It is non-blocking so a wake write can
	// never park the wrapper on a full FIFO.
	hold     *os.File
	holdMu   sync.Mutex
	holdOnce sync.Once
	// stdin is the copy from the stdin FIFO into the pipe the harness reads.
	stdin *stdinCopy
	// ctl is held read-write too, so it never reads EOF between daemons,
	// from before the harness is said to be ready until its exit is
	// recorded: a daemon can open it to write whenever it may look.
	ctl *os.File
}

func (w *wrapper) run() int {
	p, err := w.start()
	if err != nil {
		w.finish(startFailed, err.Error())
		return startFailed
	}
	defer w.release()
	defer func() { _ = w.ctl.Close() }()
	go w.control(p)
	stop := w.onHangup(p)
	defer stop()
	defer func() { w.stdin.stop(w.wakeStdin) }()
	out, err := newSegWriter(w.l, w.max)
	if err == nil {
		// Only once the stream's first segment exists: the daemon reads
		// from it as soon as it sees the harness ready.
		err = writeFile(w.l.path(readyFile), []byte(strconv.Itoa(p.PID())+"\n"))
	}
	if err != nil {
		// Without its output nobody can hear the harness: it goes, and
		// says why.
		_ = p.Signal(syscall.SIGKILL)
		code := p.ExitCode()
		w.finish(code, err.Error()+"\n"+p.Stderr())
		return code
	}
	// agentproc ends stdout once the harness has exited, within its drain
	// bound however the children it left hold it.
	_, cerr := io.Copy(out, p.Stdout)
	_ = out.Close()
	code := p.ExitCode()
	stderr := p.Stderr()
	if cerr != nil {
		stderr += "\nrpc-host: copying stdout: " + cerr.Error()
	}
	w.finish(code, stderr)
	return code
}

// start opens stdin, holding it, and runs the harness on a pipe fed from it.
func (w *wrapper) start() (*agentproc.Process, error) {
	spec, err := w.l.takeSpec()
	if err != nil {
		return nil, err
	}
	// Read-write: on Linux and macOS a FIFO opened so never blocks, and
	// counts as a writer.
	if w.hold, err = os.OpenFile(w.l.path(stdinFIFO), os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
		return nil, err
	}
	if w.ctl, err = os.OpenFile(w.l.path(ctlFIFO), os.O_RDWR, 0); err != nil {
		w.release()
		return nil, err
	}
	stdin, in, err := newStdinPipe(w.l.path(stdinFIFO))
	if err != nil {
		w.releaseAll()
		return nil, err
	}
	w.stdin = stdin
	p, err := agentproc.StartWith(context.Background(), spec, &agentproc.StartOptions{Stdin: in})
	// The child has its own copy of the pipe's read end; ours must go, or
	// it never sees EOF and the copy never sees EPIPE.
	_ = in.Close()
	if err != nil {
		stdin.stop(w.wakeStdin)
		w.releaseAll()
		return nil, err
	}
	return p, nil
}

// releaseAll lets go of both FIFOs, for a start that failed.
func (w *wrapper) releaseAll() {
	w.release()
	_ = w.ctl.Close()
}

func (w *wrapper) release() {
	w.holdOnce.Do(func() {
		w.holdMu.Lock()
		defer w.holdMu.Unlock()
		if w.hold != nil {
			_ = w.hold.Close()
		}
	})
}

// wakeStdin puts one byte into the FIFO through the hold so the copy's
// blocked read returns even if the session's directory has gone. It does
// not block: a full FIFO already has data for the reader. The daemon
// closes its stdin before ctlEOF, so a hold already closed on ctlEOF means
// the copy is seeing EOF without a wake.
func (w *wrapper) wakeStdin() {
	w.holdMu.Lock()
	defer w.holdMu.Unlock()
	if w.hold == nil {
		return
	}
	rc, err := w.hold.SyscallConn()
	if err != nil {
		return
	}
	_ = rc.Control(func(fd uintptr) {
		_, _ = syscall.Write(int(fd), []byte{0})
	})
}

// control carries out the daemon's commands until ctl is closed, once the
// exit is recorded.
func (w *wrapper) control(p *agentproc.Process) {
	sc := bufio.NewScanner(w.ctl)
	for sc.Scan() {
		switch cmd := sc.Text(); cmd {
		case ctlEOF:
			w.release()
		case ctlTerm:
			_ = p.Signal(syscall.SIGTERM)
		case ctlKill:
			_ = p.Signal(syscall.SIGKILL)
		default:
			w.logf("unknown command %q", cmd)
		}
	}
}

// onHangup ends the harness when the wrapper itself is told to go: its
// session killed (SIGHUP), or the tmux server with it. The harness is in a
// process group of its own, which no hangup reaches, and would otherwise
// work on with nobody to read it.
func (w *wrapper) onHangup(p *agentproc.Process) func() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	quit := make(chan struct{})
	go func() {
		select {
		case <-sigs:
		case <-quit:
			return
		}
		_ = p.Signal(syscall.SIGTERM)
		select {
		case <-p.Done():
		case <-time.After(hangupGrace):
			_ = p.Signal(syscall.SIGKILL)
		}
	}()
	return func() {
		signal.Stop(sigs)
		close(quit)
	}
}

// finish records stderr's tail and then, last, the exit status.
func (w *wrapper) finish(code int, stderr string) {
	if len(stderr) > stderrKeep {
		stderr = stderr[len(stderr)-stderrKeep:]
	}
	if err := writeFile(w.l.path(stderrFile), []byte(stderr)); err != nil {
		w.logf("writing %s: %v", stderrFile, err)
	}
	if err := writeFile(w.l.path(exitFile), []byte(strconv.Itoa(code)+"\n")); err != nil {
		w.logf("writing %s: %v", exitFile, err)
	}
}

func (w *wrapper) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(w.log, "rpc-host: "+format+"\n", args...)
}
