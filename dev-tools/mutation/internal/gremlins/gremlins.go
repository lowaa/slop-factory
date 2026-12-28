// Package gremlins reads the machine-readable result of one gremlins run,
// the only part of the tool this repo depends on besides its command line.
package gremlins

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// The statuses gremlins writes (internal/mutator in the pinned release).
const (
	Killed = "KILLED"
	Lived  = "LIVED"
	// TimedOut includes the build's time; RunTimedOut is the test binary's own.
	TimedOut    = "TIMED OUT"
	RunTimedOut = "RUN TIMED OUT"
	NotCovered  = "NOT COVERED"
	// NotViable doesn't build.
	NotViable = "NOT VIABLE"
	// Errored had its tests killed or never started: resources, not tests.
	Errored = "ERRORED"
	// Skipped has a //nomutant directive.
	Skipped = "SKIPPED"
)

// memoryLimit is the reason of an Errored mutant whose tests went past
// --test-memory-limit.
const memoryLimit = "memory_limit"

// schemaVersion is the report schema read here. Gremlins changes it only
// when a field is removed or changes meaning, which could change a score.
const schemaVersion = 1

// Mutation is one mutant and what the tests did with it.
type Mutation struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// File is the mutants of one source file. Name is relative to the directory
// gremlins was pointed at.
type File struct {
	Name      string     `json:"file_name"`
	Mutations []Mutation `json:"mutations"`
}

// Report is one gremlins run.
type Report struct {
	SchemaVersion int    `json:"schema_version"`
	Files         []File `json:"files"`
}

// Counts tallies mutants by outcome.
type Counts struct {
	Killed     int `json:"killed"`
	Lived      int `json:"lived"`
	TimedOut   int `json:"timed_out"`
	OverMemory int `json:"over_memory"`
	NotCovered int `json:"not_covered"`
	NotViable  int `json:"not_viable"`
	Errored    int `json:"errored"`
	Skipped    int `json:"skipped"`
}

// Add folds o into c.
func (c *Counts) Add(o Counts) {
	c.Killed += o.Killed
	c.Lived += o.Lived
	c.TimedOut += o.TimedOut
	c.OverMemory += o.OverMemory
	c.NotCovered += o.NotCovered
	c.NotViable += o.NotViable
	c.Errored += o.Errored
	c.Skipped += o.Skipped
}

// Decided is the mutants a test run ruled on: the rest say nothing about
// the tests' strength.
func (c *Counts) Decided() int { return c.caught() + c.Lived }

// caught is the mutants the tests noticed. A timeout is one, as in PIT and
// Stryker: a mutant that hangs the suite is noticed. So is one that takes
// memory without end, which only the limit keeps from the same.
func (c *Counts) caught() int { return c.Killed + c.TimedOut + c.OverMemory }

// Score is the percentage of decided mutants the tests caught. Ok is false when nothing was decided.
func (c *Counts) Score() (score float64, ok bool) {
	if c.Decided() == 0 {
		return 0, false
	}
	return 100 * float64(c.caught()) / float64(c.Decided()), true
}

// Survivor is a mutant no test caught.
type Survivor struct {
	File   string
	Line   int
	Column int
	Type   string
}

// Parse reads a report. It refuses a schema or a status it doesn't know: a
// mutant left uncounted would move the score unnoticed.
func Parse(r io.Reader) (*Report, error) {
	var rep Report
	if err := json.NewDecoder(r).Decode(&rep); err != nil {
		return nil, fmt.Errorf("reading the gremlins report: %w", err)
	}
	if err := rep.validate(); err != nil {
		return nil, fmt.Errorf("the gremlins report has %w", err)
	}
	return &rep, nil
}

func (r *Report) validate() error {
	if r.SchemaVersion != schemaVersion {
		return fmt.Errorf("schema_version %d, want %d", r.SchemaVersion, schemaVersion)
	}
	for _, f := range r.Files {
		for _, m := range f.Mutations {
			if !(&Counts{}).count(&m) {
				return fmt.Errorf("an unknown status %q (%s:%d:%d)", m.Status, f.Name, m.Line, m.Column)
			}
		}
	}
	return nil
}

// ReadFile reads the report at path.
func ReadFile(path string) (*Report, error) {
	f, err := os.Open(path) // #nosec G304 -- a file mutation.sh just had gremlins write
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	rep, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return rep, nil
}

// Direct is the report of the files in the directory itself. Gremlins walks
// the directory it is given, subdirectories too, but those are other
// packages with runs of their own: counting them here would score a package
// by tests that don't cover it and count their mutants twice.
func (r *Report) Direct() *Report {
	out := &Report{SchemaVersion: r.SchemaVersion}
	for _, f := range r.Files {
		if !strings.Contains(f.Name, "/") {
			out.Files = append(out.Files, f)
		}
	}
	return out
}

// count tallies one mutant, and reports whether it knows the status.
func (c *Counts) count(m *Mutation) bool {
	switch m.Status {
	case Killed:
		c.Killed++
	case Lived:
		c.Lived++
	case TimedOut, RunTimedOut:
		c.TimedOut++
	case NotCovered:
		c.NotCovered++
	case NotViable:
		c.NotViable++
	case Errored:
		if m.Reason == memoryLimit {
			c.OverMemory++
		} else {
			c.Errored++
		}
	case Skipped:
		c.Skipped++
	default:
		return false
	}
	return true
}

// Counts tallies every mutant in the report.
func (r *Report) Counts() Counts {
	var c Counts
	for _, f := range r.Files {
		for _, m := range f.Mutations {
			c.count(&m)
		}
	}
	return c
}

// Survivors lists the LIVED mutants by file, position and type.
func (r *Report) Survivors() []Survivor {
	var out []Survivor
	for _, f := range r.Files {
		for _, m := range f.Mutations {
			if m.Status == Lived {
				out = append(out, Survivor{File: f.Name, Line: m.Line, Column: m.Column, Type: m.Type})
			}
		}
	}
	slices.SortFunc(out, func(a, b Survivor) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column), cmp.Compare(a.Type, b.Type))
	})
	return out
}
