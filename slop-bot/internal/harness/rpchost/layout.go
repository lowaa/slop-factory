// Package rpchost hosts a programmatic harness's process in slop-bot's tmux
// server, so it can outlive the daemon that started it. tmux only keeps the
// process: a small wrapper (`slop-bot rpc-host <dir>`, Wrap) runs the
// harness with its stdin on a pipe the wrapper feeds from a FIFO it holds
// open, so the harness never sees EOF while no daemon writes (and never
// reads a FIFO, which macOS kqueue waits on badly), and copies its stdout
// into segment files, which go on growing while no daemon reads. The
// daemon's side (Host, Process) writes the FIFO, tails the segments, and
// tells the wrapper what to do over a second FIFO.
//
// Everything is in the session's directory, which only its owner can
// read:
//
//	spec.json  the command to run, with its environment: written by the
//	           daemon, read and removed by the wrapper
//	stdin      FIFO: the daemon's end of the harness's stdin, which the
//	           wrapper copies into a pipe for the harness
//	ctl        FIFO: the daemon's commands to the wrapper (ctlEOF, ...)
//	ready      written once the harness runs
//	out.<off>  stdout, in segments named by the offset of their first byte
//	           in the whole stream; a segment ends on a line boundary
//	stderr     the tail of stderr, written once the harness has exited
//	exit       the exit status, written last
//	handoff.json  what a daemon that let go of the session left the next
//	           (Handoff): written at Detach, read and removed by Adopt
package rpchost

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/rpcdriver"
)

const (
	specFile    = "spec.json"
	stdinFIFO   = "stdin"
	ctlFIFO     = "ctl"
	readyFile   = "ready"
	stderrFile  = "stderr"
	exitFile    = "exit"
	handoffFile = "handoff.json"
	segPrefix   = "out."
)

// The wrapper's commands, one per line on ctl.
const (
	// ctlEOF drops the wrapper's hold on stdin: once the daemon's end is
	// closed too, the copy passes on what is left and closes the harness's
	// pipe, so it reads EOF, which every supported harness takes as "end
	// the session".
	ctlEOF = "eof"
	// ctlTerm and ctlKill signal the harness's process group.
	ctlTerm = "term"
	ctlKill = "kill"
)

// layout names the files of the session in dir.
type layout struct{ dir string }

func (l layout) path(name string) string { return filepath.Join(l.dir, name) }

// segment is the name of the segment whose first byte is at off.
// Fixed-width hex, so names sort as offsets do.
func segment(off int64) string { return fmt.Sprintf("%s%016x", segPrefix, off) }

// segments are the offsets of the segments there are, in order.
func (l layout) segments() ([]int64, error) {
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return nil, err
	}
	var offs []int64
	for _, e := range entries {
		hex, ok := strings.CutPrefix(e.Name(), segPrefix)
		if !ok {
			continue
		}
		if off, err := strconv.ParseInt(hex, 16, 64); err == nil && off >= 0 {
			offs = append(offs, off)
		}
	}
	sort.Slice(offs, func(i, j int) bool { return offs[i] < offs[j] })
	return offs, nil
}

func (l layout) exists(name string) bool {
	_, err := os.Stat(l.path(name))
	return err == nil
}

// make creates the session's directory, empty, with its FIFOs.
func (l layout) make() error {
	if err := os.RemoveAll(l.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	for _, f := range []string{stdinFIFO, ctlFIFO} {
		if err := syscall.Mkfifo(l.path(f), 0o600); err != nil {
			return fmt.Errorf("rpchost: making %s: %w", f, err)
		}
	}
	return nil
}

// spec is spec.json: the command, its environment (which carries the
// agent's token, so never an argv) and its directory.
type spec struct {
	Path string   `json:"path"`
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
}

func (l layout) writeSpec(s *harness.LaunchSpec) error {
	b, err := json.Marshal(&spec{Path: s.Path, Args: s.Args, Env: s.Env, Dir: s.Dir})
	if err != nil {
		return err
	}
	return writeFile(l.path(specFile), b)
}

// takeSpec reads spec.json and removes it: the token in it has no business
// on disk past the start.
func (l layout) takeSpec() (*harness.LaunchSpec, error) {
	b, err := os.ReadFile(l.path(specFile))
	if err != nil {
		return nil, err
	}
	_ = os.Remove(l.path(specFile))
	var s spec
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("rpchost: reading %s: %w", specFile, err)
	}
	return &harness.LaunchSpec{Path: s.Path, Args: s.Args, Env: s.Env, Dir: s.Dir}, nil
}

// Handoff is the rpc driver's, which the host keeps for the next daemon.
type Handoff = rpcdriver.Handoff

func (l layout) writeHandoff(h *Handoff) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return writeFile(l.path(handoffFile), b)
}

// takeHandoff reads the handoff and removes it, so it is taken once: a
// daemon that took it and then went without leaving its own has left
// nothing to adopt from. ok is false when there is none.
func (l layout) takeHandoff() (h *Handoff, ok bool, err error) {
	b, err := os.ReadFile(l.path(handoffFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := os.Remove(l.path(handoffFile)); err != nil {
		return nil, false, err
	}
	h = &Handoff{}
	if err := json.Unmarshal(b, h); err != nil {
		return nil, false, fmt.Errorf("rpchost: reading %s: %w", handoffFile, err)
	}
	if h.Offset < 0 {
		return nil, false, fmt.Errorf("rpchost: %s has a negative offset", handoffFile)
	}
	return h, true, nil
}

// exitStatus is the exit file's status; ok is false while there is none.
func (l layout) exitStatus() (code int, ok bool, err error) {
	b, err := os.ReadFile(l.path(exitFile))
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	code, err = strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false, fmt.Errorf("rpchost: reading %s: %w", exitFile, err)
	}
	return code, true, nil
}

// stderr is what the wrapper kept of the harness's stderr, "" before it
// has exited.
func (l layout) stderr() string {
	f, err := os.Open(l.path(stderrFile))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, stderrKeep))
	return string(b)
}

// writeFile writes b to path whole or not at all: a reader polling for it
// never sees it half written.
func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
