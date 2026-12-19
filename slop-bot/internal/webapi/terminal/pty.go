package terminal

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

type process struct {
	cmd    *exec.Cmd
	master *os.File
	exited chan struct{}
}

func start(spec *harness.LaunchSpec) (*process, error) {
	cmd := exec.Command(spec.Path, spec.Args...) // #nosec G204 G702 -- driver supplies executable and argv, browser can only select an existing worker
	cmd.Dir = spec.Dir
	cmd.Env = append(slices.Clone(spec.Env), "TERM=xterm-256color", "COLORTERM=truecolor")
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, master: master, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.exited) }()
	pollable, err := pollableMaster(master)
	if err != nil {
		p.close()
		return nil, err
	}
	_ = master.Close()
	p.master = pollable
	return p, nil
}

func pollableMaster(master *os.File) (*os.File, error) {
	// On macOS the PTY library uses os.NewFile on a blocking descriptor.
	// Go registers it with the poller only if it is nonblocking at creation.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), master.Name()), nil
}

func (p *process) close() {
	_ = p.master.Close()
	_ = p.cmd.Process.Signal(syscall.SIGHUP)
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}

func (p *process) apply(ctx context.Context, att *agents.Attachment, f frame) error {
	if f.data == nil {
		return p.resize(f)
	}
	if att.Join {
		ctx, cancel := context.WithTimeout(ctx, ioTimeout)
		defer cancel()
		return att.Input(ctx, f.data)
	}
	if err := p.master.SetWriteDeadline(time.Now().Add(ioTimeout)); err != nil {
		return err
	}
	_, err := p.master.Write(f.data)
	return err
}

func (p *process) resize(f frame) error {
	raw, err := p.master.SyscallConn()
	if err != nil {
		return err
	}
	var resizeErr error
	if err := raw.Control(func(fd uintptr) {
		resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: f.rows, Col: f.cols})
	}); err != nil {
		return err
	}
	return resizeErr
}
