package rpcdriver

import (
	"context"
	"io"
	"syscall"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/agentproc"
)

// Process is a harness's running process, as the driver uses it.
type Process interface {
	Stdin() io.WriteCloser
	// Stdout reaches EOF once the process has exited and its output is
	// drained.
	Stdout() io.ReadCloser
	// Done is closed once the process has exited.
	Done() <-chan struct{}
	// ExitCode waits for the exit: 128+n for death by signal n.
	ExitCode() int
	// Stderr is the tail of what it wrote to stderr.
	Stderr() string
	Signal(sig syscall.Signal) error
	// Kill ends it and waits for the exit.
	Kill()
}

// Launcher starts spec's process.
type Launcher func(ctx context.Context, spec *harness.LaunchSpec) (Process, error)

// child is agentproc's process as a Process.
type child struct{ p *agentproc.Process }

func launchChild(ctx context.Context, spec *harness.LaunchSpec) (Process, error) {
	p, err := agentproc.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &child{p: p}, nil
}

func (c *child) Stdin() io.WriteCloser           { return c.p.Stdin }
func (c *child) Stdout() io.ReadCloser           { return c.p.Stdout }
func (c *child) Done() <-chan struct{}           { return c.p.Done() }
func (c *child) ExitCode() int                   { return c.p.ExitCode() }
func (c *child) Stderr() string                  { return c.p.Stderr() }
func (c *child) Signal(sig syscall.Signal) error { return c.p.Signal(sig) }
func (c *child) Kill()                           { c.p.Kill() }
