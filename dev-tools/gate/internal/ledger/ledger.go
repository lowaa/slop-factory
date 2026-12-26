// Package ledger is what is running and waiting on this machine: a directory
// with one file per run.
//
// Each owner keeps its own file locked for as long as it lives, so a file
// whose lock is free was left by a run that died, and is removed. That is why
// it needs no daemon and no clean-up. The Python script this tool replaces
// shares the directory, so the names, the locks and the fields are a contract.
package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

const (
	dirName   = "slop-gates.d"
	mutexName = ".mutex"
	noteLen   = 200
)

// Runs behind a plain flock(1), or a gate from before the ledger, hold these.
var oldLocks = []string{"slop-gates.lock", "slop-gates.2.lock"}

// oldNeed is what a run holding one of those counts as.
var oldNeed = queue.Need{CPUs: 8, MemGB: 8}

var notePattern = regexp.MustCompile(`(?s)^pid (\d+) in (.*?): (.*)$`)

// record is a run's file. The script needs every field but those that may be
// left out, which it and older gates ignore.
type record struct {
	CPUs    float64 `json:"cpus"`
	MemGB   float64 `json:"mem_gb"`
	Running bool    `json:"running"`
	Since   float64 `json:"since"`
	Note    string  `json:"note"`
	Seconds float64 `json:"seconds"`
	Passed  bool    `json:"passed,omitempty"`
	Hold    string  `json:"hold,omitempty"`
	// A gate from before it takes the name for held by one run alone, and so
	// waits for every run that shares it.
	Share queue.Share `json:"share,omitempty"`
}

// Ledger is the directory. Now is the clock.
type Ledger struct {
	cache string
	Now   func() time.Time
}

// Open makes the ledger under a cache directory, if it isn't there yet.
func Open(cache string) (*Ledger, error) {
	l := &Ledger{cache: cache, Now: time.Now}
	if err := os.MkdirAll(l.dir(), 0o750); err != nil {
		return nil, fmt.Errorf("making the ledger: %w", err)
	}
	return l, nil
}

func (l *Ledger) dir() string { return filepath.Join(l.cache, dirName) }

// Entries is every live run, in the order of their names.
func (l *Ledger) Entries() ([]*queue.Entry, error) {
	var found []*queue.Entry
	err := l.locked(func() (err error) {
		found, err = l.entries()
		return err
	})
	return found, err
}

// locked runs do while no other gate reads or changes the ledger.
func (l *Ledger) locked(do func() error) error {
	mutex, err := os.OpenFile(filepath.Join(l.dir(), mutexName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("locking the ledger: %w", err)
	}
	defer func() { _ = mutex.Close() }()
	if err := flock(mutex, syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking the ledger: %w", err)
	}
	return do()
}

func (l *Ledger) entries() ([]*queue.Entry, error) {
	paths, err := filepath.Glob(filepath.Join(l.dir(), "[01]-*"))
	if err != nil {
		return nil, fmt.Errorf("reading the ledger: %w", err)
	}
	var found []*queue.Entry
	for _, path := range paths {
		e, err := l.read(path)
		if err != nil {
			return nil, fmt.Errorf("reading the ledger: %w", err)
		}
		if e != nil {
			found = append(found, e)
		}
	}
	old, err := l.oldRuns()
	return append(found, old...), err
}

// read is the run whose file path is, or nil if it has died.
func (l *Ledger) read(path string) (*queue.Entry, error) {
	f, err := os.Open(path) // #nosec G304 -- a file of the ledger
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	switch err := flock(f, syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return nil, os.Remove(path)
	case !errors.Is(err, syscall.EWOULDBLOCK):
		return nil, err
	}
	var r record
	if err := json.NewDecoder(f).Decode(&r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	e := &queue.Entry{
		Name: filepath.Base(path), Need: queue.Need{CPUs: r.CPUs, MemGB: r.MemGB}, Hold: r.Hold, Share: r.Share, Running: r.Running,
		Since: fromSeconds(r.Since), Length: time.Duration(r.Seconds * float64(time.Second)),
		Passed: r.Passed, Note: r.Note,
	}
	if m := notePattern.FindStringSubmatch(r.Note); m != nil {
		e.PID, _ = strconv.Atoi(m[1])
		e.Dir, e.Command = m[2], m[3]
		e.Caller = worktree(e.Dir)
	}
	return e, nil
}

func (l *Ledger) oldRuns() ([]*queue.Entry, error) {
	var found []*queue.Entry
	for _, name := range oldLocks {
		f, err := os.Open(filepath.Join(l.cache, name)) // #nosec G304 -- a fixed name in the ledger's directory
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		err = flock(f, syscall.LOCK_SH|syscall.LOCK_NB)
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			found = append(found, &queue.Entry{
				Name: name, Need: oldNeed, Running: true, Since: l.Now(), Note: "a run holding the old lock " + name,
			})
		}
	}
	return found, nil
}

// Request is what a run asks for when it joins the line.
type Request struct {
	Need    queue.Need
	Hold    string        // "" where it needs no name
	Share   queue.Share   // whether another run may have the name too
	Length  time.Duration // 0 where it isn't known
	Urgent  bool
	Dir     string
	Command string
}

// Place is a run's place in the ledger, from joining the line to its end.
type Place struct {
	ledger *Ledger
	name   string
	file   *os.File
	record record
}

// Join puts a run in the line. Release the place when the run is over.
func (l *Ledger) Join(q *Request) (*Place, error) {
	command := []rune(q.Command)
	p := &Place{ledger: l, record: record{
		CPUs: q.Need.CPUs, MemGB: q.Need.MemGB, Hold: q.Hold, Share: q.Share, Seconds: q.Length.Seconds(),
		Note: fmt.Sprintf("pid %d in %s: %s", os.Getpid(), q.Dir, string(command[:min(noteLen, len(command))])),
	}}
	first := 1
	if q.Urgent {
		first = 0
	}
	err := l.locked(func() error {
		now := l.Now()
		p.name = fmt.Sprintf("%d-%020d-%d", first, now.UnixNano(), os.Getpid())
		p.record.Since = toSeconds(now)
		f, err := os.OpenFile(p.path(), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600) // #nosec G304 -- a file of the ledger
		if err != nil {
			return err
		}
		p.file = f
		if err := flock(f, syscall.LOCK_EX); err != nil {
			return err
		}
		return p.write()
	})
	if err != nil {
		if p.file != nil {
			_ = p.file.Close()
			_ = os.Remove(p.path())
		}
		return nil, fmt.Errorf("joining the line: %w", err)
	}
	return p, nil
}

func (p *Place) path() string { return filepath.Join(p.ledger.dir(), p.name) }

func (p *Place) write() error {
	// Indented by nothing, for the space after each colon: the script writes
	// one, and what greps these files looks for it.
	data, err := json.MarshalIndent(&p.record, "", "")
	if err != nil {
		return err
	}
	if err := p.file.Truncate(0); err != nil {
		return err
	}
	_, err = p.file.WriteAt(data, 0)
	return err
}

// TryStart reserves the run's share if the rules let it start now.
func (p *Place) TryStart(rules *queue.Rules) (bool, error) {
	started := false
	err := p.ledger.locked(func() error {
		entries, err := p.ledger.entries()
		if err != nil {
			return err
		}
		now := p.ledger.Now()
		decision := rules.Decide(p.name, entries, now)
		if !decision.Start {
			return nil
		}
		p.record.Running, p.record.Passed, p.record.Since = true, decision.Passes, toSeconds(now)
		if err := p.write(); err != nil {
			return fmt.Errorf("reserving: %w", err)
		}
		started = true
		return nil
	})
	return started, err
}

// Release gives up the place, and what it reserved.
func (p *Place) Release() error {
	return p.ledger.locked(func() error {
		return errors.Join(os.Remove(p.path()), p.file.Close())
	})
}

// worktree is the root of the Git worktree dir is in, or dir itself.
func worktree(dir string) string {
	for at := dir; ; at = filepath.Dir(at) {
		if _, err := os.Stat(filepath.Join(at, ".git")); err == nil {
			return at
		}
		if at == filepath.Dir(at) {
			return dir
		}
	}
}

func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how) // #nosec G115 -- a file descriptor
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func toSeconds(t time.Time) float64 { return float64(t.Unix()) + float64(t.Nanosecond())/1e9 }

func fromSeconds(s float64) time.Time {
	whole, part := math.Modf(s)
	return time.Unix(int64(whole), int64(part*1e9))
}
