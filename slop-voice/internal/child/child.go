// Package child runs native engines in processes of their own, so that one
// that crashes takes nothing else with it.
package child

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ErrNotInstalled means the engine's program isn't there.
var ErrNotInstalled = errors.New("child: the engine isn't installed")

const defaultGrace = 5 * time.Second

// Options say what to run.
type Options struct {
	Path string
	Args []string
	// Env is all of its environment: it gets none of ours, which can hold keys.
	Env []string
	// Pipes connects In and Out, and has Stop close In to end the child. For
	// a child without them, Stop sends SIGTERM.
	Pipes bool
	// Grace is how long Stop lets it finish by itself. 0 is 5 seconds.
	Grace time.Duration
}

// Process is a running child. It ends with this process, however this one
// ends. What it prints to stderr is dropped, as an engine may quote what it
// works on, and it leaves no core file, which would hold that too.
type Process struct {
	// In and Out are its stdin and stdout, if it has Pipes. Whoever reads Out
	// closes it.
	In  io.WriteCloser
	Out io.ReadCloser
	Pid int

	grace time.Duration
	self  *os.Process
	done  chan struct{}
}

// Start runs the child. It isn't tied to any context: end it with Stop.
func Start(o *Options) (*Process, error) {
	cmd := exec.Command(o.Path, o.Args...) // #nosec G204 -- our own engines
	cmd.Env = append([]string{}, o.Env...) // not nil, which means ours
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGKILL,
		Setpgid:   true, // Ctrl-C is ours to handle, and then we stop it
	}
	p := &Process{grace: o.Grace, done: make(chan struct{})}
	if p.grace == 0 {
		p.grace = defaultGrace
	}
	if o.Pipes {
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		// Not StdoutPipe: Wait would close it with output still unread.
		out, write, err := os.Pipe()
		if err != nil {
			return nil, errors.Join(err, in.Close())
		}
		defer func() { _ = write.Close() }() // the child has its own
		cmd.Stdout = write
		p.In, p.Out = in, out
	}
	started := make(chan error, 1)
	go func() {
		// Pdeathsig is sent when the thread that started the child ends, so
		// that thread has to stay.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		_ = cmd.Wait() // how it ended makes no difference: it is gone
		close(p.done)
	}()
	if err := <-started; err != nil {
		if p.Out != nil {
			_ = p.Out.Close()
		}
		if errors.Is(err, syscall.ENOENT) {
			return nil, ErrNotInstalled
		}
		return nil, fmt.Errorf("child: %w", err)
	}
	p.Pid, p.self = cmd.Process.Pid, cmd.Process
	// The child runs already, but has nothing to give away before we return.
	err := unix.Prlimit(p.Pid, unix.RLIMIT_CORE, &unix.Rlimit{}, nil)
	if err != nil && !errors.Is(err, unix.ESRCH) { // it has ended
		p.Kill()
		if p.Out != nil {
			_ = p.Out.Close()
		}
		return nil, fmt.Errorf("child: turning core files off: %w", err)
	}
	return p, nil
}

// Done is closed once the child has ended.
func (p *Process) Done() <-chan struct{} { return p.done }

// Kill ends it at once.
func (p *Process) Kill() {
	_ = p.self.Kill()
	<-p.done
}

// Stop tells it to end, and kills it if it doesn't.
func (p *Process) Stop() {
	if p.In != nil {
		_ = p.In.Close()
	} else {
		_ = p.self.Signal(syscall.SIGTERM)
	}
	t := time.NewTimer(p.grace)
	defer t.Stop()
	select {
	case <-p.done:
	case <-t.C:
		p.Kill()
	}
}

// Instance is a running child, with whatever its owner needs to talk to it.
type Instance interface {
	// Done is closed once it can no longer be used.
	Done() <-chan struct{}
	Stop()
}

// ErrClosed means the child was closed for good.
var ErrClosed = errors.New("child: closed")

// Kept is a child that is started when it is needed, and again after it has
// crashed. A child that keeps crashing fails each call, and no more often.
type Kept[T Instance] struct {
	open func() (T, error)

	mu      sync.Mutex
	now     T
	running bool
	closed  bool
}

// Keep starts nothing yet.
func Keep[T Instance](open func() (T, error)) *Kept[T] { return &Kept[T]{open: open} }

// Get is the running child, started if there is none.
func (k *Kept[T]) Get() (T, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var none T
	if k.closed {
		return none, ErrClosed
	}
	if k.running {
		select {
		case <-k.now.Done():
			k.running = false
			k.now.Stop()
		default:
			return k.now, nil
		}
	}
	made, err := k.open()
	if err != nil {
		return none, err
	}
	k.now, k.running = made, true
	return made, nil
}

// Close stops the child and starts no other.
func (k *Kept[T]) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.running {
		k.now.Stop()
	}
	k.closed, k.running = true, false
}
