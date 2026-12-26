// Package runlog is the log of finished runs, one JSON object a line, and what
// it teaches about the next ones. The Python script this tool replaces
// appends to the same file, so its fields are a contract.
package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

const (
	learnFrom  = 5
	commandLen = 500
	// A shorter run says too little about the cores it uses.
	shortSeconds = 5
	// Containers belong to the Docker daemon, so their use isn't in the log.
	// A run that seems to use fewer cores than this is one of those.
	leastCPUs = 0.5
	// Reserved on top of the highest memory use seen.
	memHeadroom = 1.25
	minCPUs     = 1
	minMemGB    = 1
)

// Run is a finished run.
type Run struct {
	At       string  `json:"at"`
	Dir      string  `json:"cwd"`
	Command  string  `json:"command"`
	Waited   float64 `json:"waited_s"`
	Ran      float64 `json:"ran_s"`
	CPU      float64 `json:"cpu_s"`
	PeakGB   float64 `json:"peak_gb"`
	CPUs     float64 `json:"cpus"`
	MemGB    float64 `json:"mem_gb"`
	Exit     int     `json:"exit"`
	TimedOut bool    `json:"timed_out"`
	// Hold is the name it had, and Share whether another run could have it too.
	Hold  string      `json:"hold,omitempty"`
	Share queue.Share `json:"share,omitempty"`
}

// logged is how finely the log has times: runs that took turns may seem to
// overlap by that.
const logged = 2 * time.Second

// Beside is whether r had its name together with other.
func (r *Run) Beside(other *Run) bool {
	if r == other || r.Hold == "" || r.Hold != other.Hold || !r.Share.With(other.Share) {
		return false
	}
	start := func(r *Run) time.Time { return r.Time().Add(-time.Duration(r.Ran * float64(time.Second))) }
	return r.Time().Sub(start(other)) >= logged && other.Time().Sub(start(r)) >= logged
}

// Time is when it finished, or the zero time if the log doesn't say.
func (r *Run) Time() time.Time {
	at, _ := time.Parse(time.RFC3339, r.At)
	return at
}

// Command is a command line as the log has it.
func Command(line string) string {
	runes := []rune(line)
	return string(runes[:min(commandLen, len(runes))])
}

// Log is the file.
type Log struct{ Path string }

// Append adds a run.
func (l *Log) Append(r *Run) error {
	rounded := *r
	rounded.Waited, rounded.Ran, rounded.CPU = round(r.Waited, 10), round(r.Ran, 10), round(r.CPU, 10)
	rounded.PeakGB = round(r.PeakGB, 100)
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(&rounded); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// One write, so that runs finishing together don't mix their lines.
	_, err = f.Write(line.Bytes())
	return errors.Join(err, f.Close())
}

func round(v, per float64) float64 { return math.Round(v*per) / per }

// Runs is every run in the log, oldest first. A line that can't be read, as a
// full disk leaves, is skipped: what the others teach still holds.
func (l *Log) Runs() ([]*Run, error) {
	data, err := os.ReadFile(l.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the log: %w", err)
	}
	var runs []*Run
	for line := range bytes.Lines(data) {
		r := &Run{}
		if json.Unmarshal(line, r) == nil {
			runs = append(runs, r)
		}
	}
	return runs, nil
}

// ticket is how slop-bot spells a ticket in a worktree's name: a number, or
// another system's id with its capitals and punctuation as _<hex>. An id with
// neither can't be told from a word (tax-app), so it isn't taken for one.
const ticket = `t(?:\d+|\w*_[2-5][0-9a-f]\w*)`

var (
	ticketWorktree = regexp.MustCompile(`.*/` + ticket + `-`)
	ticketName     = regexp.MustCompile(`\b` + ticket + `\b`)
)

// Job is a check, whichever ticket's worktree it runs in.
type Job struct{ Repo, Command string }

// JobOf is the job a command in a directory is.
func JobOf(dir, command string) Job {
	return Job{ticketWorktree.ReplaceAllString(dir, ""), ticketName.ReplaceAllString(command, "t")}
}

// Learnt is what a job's last good runs say about its next one.
type Learnt struct {
	Need queue.Need
	// Length is the longest of them, or 0 where there were none.
	Length time.Duration
	// CPUs and Mem are whether the need was measured, not the default.
	CPUs, Mem bool
}

// Learn is what the runs say about a job, with the default where they don't.
func Learn(runs []*Run, job Job, fallback queue.Need) *Learnt {
	var seconds, cpus, mem []float64
	for _, r := range slices.Backward(runs) {
		if r.Exit != 0 || JobOf(r.Dir, r.Command) != job {
			continue
		}
		if len(seconds) < learnFrom {
			seconds = append(seconds, r.Ran)
		}
		if r.Ran < shortSeconds {
			continue
		}
		cpus, mem = append(cpus, r.CPU/r.Ran), append(mem, r.PeakGB)
		if len(cpus) == learnFrom {
			break
		}
	}
	learnt := &Learnt{Need: fallback}
	if len(seconds) > 0 {
		learnt.Length = time.Duration(slices.Max(seconds) * float64(time.Second))
	}
	if len(cpus) == 0 || slices.Max(cpus) < leastCPUs {
		return learnt
	}
	learnt.CPUs, learnt.Need.CPUs = true, max(minCPUs, math.Ceil(slices.Max(cpus)))
	if peak := slices.Max(mem); peak > 0 {
		learnt.Mem, learnt.Need.MemGB = true, max(minMemGB, math.Ceil(peak*memHeadroom))
	}
	return learnt
}
