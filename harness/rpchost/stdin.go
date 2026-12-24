package rpchost

import (
	"os"
	"sync"
	"syscall"
)

// stdinCopy feeds the harness's stdin pipe from the session's stdin FIFO.
//
// The harness reads an ordinary pipe, not the FIFO: on macOS kqueue does not
// work properly with FIFOs (go.dev/issue/24164), and Node waits on stdin with
// kqueue, so a FIFO that fills while Node sleeps leaves the daemon's writer
// stuck. The wrapper reads the FIFO with plain blocking reads (never Go's
// event loop, which moves FIFOs out of kqueue on Darwin anyway) and copies
// what it reads into the pipe; the FIFO keeps its ordering, EOF and
// between-daemon semantics, and only the wrapper touches it.
type stdinCopy struct {
	fifo string
	in   *os.File // FIFO read end: plain blocking reads
	out  *os.File // pipe write end: the harness reads the other end

	done     chan struct{} // closed when the copy goroutine has returned
	stopCh   chan struct{} // closed to end the copy
	stopOnce sync.Once
	outOnce  sync.Once
}

// newStdinPipe opens the FIFO read end and the pipe the harness will read,
// and starts the copy into it. The caller gives the returned read end to the
// harness and closes its own copy once the harness has started.
func newStdinPipe(fifo string) (*stdinCopy, *os.File, error) {
	// syscall.Open keeps the FIFO out of the runtime poller on every
	// platform: os.NewFile with a blocking fd reads it with plain blocking
	// syscalls, which is what Darwin's kqueue cannot do for a FIFO.
	fd, err := syscall.Open(fifo, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	in := os.NewFile(uintptr(fd), fifo)
	r, w, err := os.Pipe()
	if err != nil {
		_ = in.Close()
		return nil, nil, err
	}
	c := &stdinCopy{
		fifo:   fifo,
		in:     in,
		out:    w,
		done:   make(chan struct{}),
		stopCh: make(chan struct{}),
	}
	go c.copy()
	return c, r, nil
}

func (c *stdinCopy) copy() {
	defer close(c.done)
	defer c.closeIn()
	defer c.closeOut()
	buf := make([]byte, 32<<10)
	for {
		n, rerr := c.in.Read(buf)
		if n > 0 && !c.stopped() {
			if _, werr := c.out.Write(buf[:n]); werr != nil {
				return
			}
		}
		if rerr != nil || c.stopped() {
			return
		}
	}
}

func (c *stdinCopy) stopped() bool {
	select {
	case <-c.stopCh:
		return true
	default:
		return false
	}
}

func (c *stdinCopy) closeIn() { _ = c.in.Close() }

func (c *stdinCopy) closeOut() {
	c.outOnce.Do(func() { _ = c.out.Close() })
}

// stop ends the copy once the harness has gone, and waits for it so nothing
// is left reading the FIFO or writing the pipe.
func (c *stdinCopy) stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
		c.closeOut() // wakes a copy blocked writing to a pipe nobody reads
		c.wakeRead() // wakes a copy blocked reading an empty FIFO
		<-c.done
	})
}

// wakeRead puts one byte into the FIFO so a blocked read returns: the copy
// sees stopCh closed and drops it. A full FIFO already has data for the
// reader, and no reader means there is no blocked read to wake.
func (c *stdinCopy) wakeRead() {
	fd, err := syscall.Open(c.fifo, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	defer func() { _ = syscall.Close(fd) }()
	_, _ = syscall.Write(fd, []byte{0})
}
