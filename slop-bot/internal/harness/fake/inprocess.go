package fake

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

// launchInProcess runs the fake's rpc mode on a goroutine of the test's own
// process, behind the rpc driver's process seam: what the driver and the
// Controller see is what the fake in its own process gives them, without
// the cost of starting one per conversation. spec is what the fake would
// have been started with; its Path is not run.
func launchInProcess(_ context.Context, spec *harness.LaunchSpec) (rpcdriver.Process, error) {
	if len(spec.Args) > 0 && spec.Args[0] != "--resume" {
		return nil, errors.New("fake: in process, only the rpc mode runs")
	}
	env := map[string]string{}
	for _, kv := range spec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	ctx, kill := context.WithCancel(context.Background())
	p := &inProcess{stdin: stdinW, stdout: stdoutR, kill: kill, done: make(chan struct{})}
	go func() {
		defer kill()
		code := run(&runOptions{
			args: spec.Args, stdin: stdinR, stdout: stdoutW,
			getenv: func(k string) string { return env[k] },
			env:    spec.Env, dir: spec.Dir, ctx: ctx,
		})
		p.exited(code)
		// As a process's exit closes its pipes: the driver reads to EOF
		// and then the exit, and a write to stdin fails.
		_ = stdinR.CloseWithError(io.ErrClosedPipe)
		_ = stdoutW.Close()
	}()
	return p, nil
}

// inProcess is one in-process run of the fake, as a rpcdriver.Process.
type inProcess struct {
	stdin  *io.PipeWriter
	stdout *io.PipeReader

	signalled sync.Once
	// kill ends the run's context: the fake's signal.
	kill context.CancelFunc

	mu sync.Mutex
	// sig is the first signal, which ends the run as it would the process.
	sig  syscall.Signal
	code int
	done chan struct{}
}

func (p *inProcess) exited(code int) {
	p.mu.Lock()
	if code == stoppedCode {
		code = 128 + int(p.sig)
	}
	p.code = code
	p.mu.Unlock()
	close(p.done)
}

func (p *inProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *inProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *inProcess) Done() <-chan struct{} { return p.done }
func (p *inProcess) Stderr() string        { return "" }

func (p *inProcess) ExitCode() int {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code
}

// Signal ends the run, whatever sig is: the fake in its own process
// handles no signal, so each one kills it.
func (p *inProcess) Signal(sig syscall.Signal) error {
	p.signalled.Do(func() {
		p.mu.Lock()
		p.sig = sig
		p.mu.Unlock()
		p.kill()
	})
	return nil
}

func (p *inProcess) Kill() {
	_ = p.Signal(syscall.SIGKILL)
	<-p.done
}
