// Package ticketservertest runs the real slop-tickets for tests: the
// program itself, as another host would.
package ticketservertest

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

const program = "github.com/lowaa/slop-factory/slop-tickets/cmd/slop-tickets"

// build makes the program once for the test binary's run.
var build = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "slop-tickets-test-")
	if err != nil {
		return "", err
	}
	built.Lock()
	built.dir = dir
	built.Unlock()
	bin := filepath.Join(dir, "slop-tickets")
	out, err := exec.Command("go", "build", "-o", bin, program).CombinedOutput() // #nosec G204 -- this repo's own program
	if err != nil {
		return "", fmt.Errorf("building slop-tickets: %w\n%s", err, out)
	}
	return bin, nil
})

var built struct {
	sync.Mutex
	dir string
}

// Remove deletes the built program: a TestMain calls it last.
func Remove() {
	built.Lock()
	defer built.Unlock()
	if built.dir != "" {
		_ = os.RemoveAll(built.dir)
	}
}

// Server is a slop-tickets over a database of its own.
type Server struct {
	t   testing.TB
	bin string
	// DB is its database. Addr is where it listens, the same after a
	// restart.
	DB, Addr string
	args     []string
	cmd      *exec.Cmd
	drained  chan struct{}
}

// New makes a server with no tickets, and starts it. args are more of
// serve's flags.
func New(t testing.TB, args ...string) *Server {
	t.Helper()
	s := NewAt(t, filepath.Join(t.TempDir(), "tickets.db"), args...)
	s.Start()
	return s
}

// NewAt is a server over the database at db, not started.
func NewAt(t testing.TB, db string, args ...string) *Server {
	t.Helper()
	bin, err := build()
	require.NoError(t, err)
	s := &Server{t: t, bin: bin, DB: db, Addr: "127.0.0.1:0", args: args}
	t.Cleanup(s.Stop)
	return s
}

// URL is its address for a client.
func (s *Server) URL() string { return "http://" + s.Addr }

var serving = regexp.MustCompile(`msg="serving tickets" address=(\S+)`)

// Start starts it, and returns once it listens.
func (s *Server) Start() {
	s.t.Helper()
	require.Nil(s.t, s.cmd, "it is running")
	s.cmd = exec.Command(s.bin, append([]string{"serve", "--db", s.DB, "--listen", s.Addr}, s.args...)...) // #nosec G204 -- as above
	errs, err := s.cmd.StderrPipe()
	require.NoError(s.t, err)
	require.NoError(s.t, s.cmd.Start())
	var said bytes.Buffer
	lines := bufio.NewScanner(errs)
	for lines.Scan() {
		said.WriteString(lines.Text() + "\n")
		if m := serving.FindStringSubmatch(lines.Text()); m != nil {
			s.Addr = m[1]
			s.drained = make(chan struct{})
			go func() {
				defer close(s.drained)
				_, _ = io.Copy(io.Discard, errs)
			}()
			return
		}
	}
	_ = s.cmd.Wait()
	s.cmd = nil
	require.FailNow(s.t, "slop-tickets didn't start", said.String())
}

// Stop stops it, if it runs. Its tickets stay.
func (s *Server) Stop() { s.end(syscall.SIGTERM) }

// Kill ends it with no warning.
func (s *Server) Kill() { s.end(syscall.SIGKILL) }

func (s *Server) end(sig os.Signal) {
	if s.cmd == nil {
		return
	}
	_ = s.cmd.Process.Signal(sig)
	<-s.drained
	_ = s.cmd.Wait()
	s.cmd = nil
}

// Run runs one of its commands on the database, and returns what it printed.
func (s *Server) Run(args ...string) string {
	s.t.Helper()
	cmd := exec.Command(s.bin, append(args, "--db", s.DB)...) // #nosec G204 -- as above
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	require.NoError(s.t, cmd.Run(), "slop-tickets %v: %s", args, errs.String())
	return out.String()
}

// TokenFile makes machine's token for user, in a file as slop-bot reads it.
func (s *Server) TokenFile(user, machine string) string {
	s.t.Helper()
	path := filepath.Join(s.t.TempDir(), "token")
	require.NoError(s.t, os.WriteFile(path, []byte(s.Run("token", "create", "--user", user, "--machine", machine)), 0o600))
	return path
}
