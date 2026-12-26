package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
)

// statusJSON is `--status -o json`. Other tools read it: add fields, but
// don't rename or drop any.
type statusJSON struct {
	Budget   needJSON  `json:"budget"`
	Reserved needJSON  `json:"reserved"`
	Runs     []runJSON `json:"runs"`
	MemLimit limitJSON `json:"mem_limit"`
}

// limitJSON is what a run's memory is held to: Factor times its reservation,
// at least MinGB and at most the budget. Without a limit, Reason says why.
type limitJSON struct {
	Enforced bool    `json:"enforced"`
	Factor   float64 `json:"factor"`
	MinGB    float64 `json:"min_gb"`
	Reason   string  `json:"reason,omitempty"`
}

type needJSON struct {
	CPUs  float64 `json:"cpus"`
	MemGB float64 `json:"mem_gb"`
}

type runJSON struct {
	State           string    `json:"state"`
	Urgent          bool      `json:"urgent"`
	Since           time.Time `json:"since"`
	ExpectedSeconds *float64  `json:"expected_seconds"`
	needJSON
	// Hold is the name it has, or waits for.
	Hold string `json:"hold,omitempty"`
	// Share is light or heavy where another run may have the name too.
	Share   queue.Share `json:"share,omitempty"`
	PID     int         `json:"pid"`
	Dir     string      `json:"cwd"`
	Command string      `json:"command"`
	Note    string      `json:"note"`
}

func (g *gate) status(asJSON bool) error {
	entries, err := g.ledger.Entries()
	if err != nil {
		return err
	}
	running := queue.Running(entries)
	var used queue.Need
	for _, e := range running {
		used.CPUs += e.Need.CPUs
		used.MemGB += e.Need.MemGB
	}
	shown := append(running, g.settings.Rules.Line(entries)...)
	if asJSON {
		return g.statusJSON(shown, used)
	}
	budget := g.settings.Rules.Budget
	_, _ = fmt.Fprintf(g.app.Out, "reserved: %g of %g cores, %g of %g GB\n", used.CPUs, budget.CPUs, used.MemGB, budget.MemGB)
	limit := g.limit()
	if limit.Enforced {
		_, _ = fmt.Fprintf(g.app.Out, "memory limit: %g times what a run reserved, at least %g GB\n", limit.Factor, min(limit.MinGB, budget.MemGB))
	} else {
		_, _ = fmt.Fprintf(g.app.Out, "no memory limit on runs: %s\n", limit.Reason)
	}
	for _, e := range shown {
		_, _ = fmt.Fprintf(g.app.Out, "  %s %.0fm  %s  %s\n", state(e), g.ledger.Now().Sub(e.Since).Minutes(), share(e), e.Note)
	}
	return nil
}

func (g *gate) limit() limitJSON {
	l := limitJSON{Factor: g.settings.Cap.Factor, MinGB: g.settings.Cap.MinGB}
	if l.Factor == 0 {
		l.Reason = "mem_limit_factor is 0"
	} else if err := g.app.Limits.Available(); err != nil {
		l.Reason = err.Error()
	}
	l.Enforced = l.Reason == ""
	return l
}

func (g *gate) statusJSON(shown []*queue.Entry, used queue.Need) error {
	s := &statusJSON{Budget: needJSON(g.settings.Rules.Budget), Reserved: needJSON(used), Runs: []runJSON{}, MemLimit: g.limit()}
	for _, e := range shown {
		r := runJSON{
			State: state(e), Urgent: e.Urgent(), Since: e.Since.UTC(), needJSON: needJSON(e.Need), Hold: e.Hold, Share: e.Share,
			PID: e.PID, Dir: e.Dir, Command: e.Command, Note: e.Note,
		}
		if e.Length > 0 {
			seconds := e.Length.Seconds()
			r.ExpectedSeconds = &seconds
		}
		s.Runs = append(s.Runs, r)
	}
	enc := json.NewEncoder(g.app.Out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(s)
}

// share is what a run has, or waits for.
func share(e *queue.Entry) string {
	switch {
	case e.Hold == "":
		return e.Need.String()
	case e.Running:
		return fmt.Sprintf("%s, holds %s", e.Need, named(e.Hold, e.Share))
	}
	return fmt.Sprintf("%s, wants %s", e.Need, named(e.Hold, e.Share))
}

// named is a name and how a run shares it.
func named(hold string, share queue.Share) string {
	if share == queue.Alone {
		return hold
	}
	return fmt.Sprintf("%s (%s)", hold, share)
}

func state(e *queue.Entry) string {
	if e.Running {
		return "running"
	}
	return "waiting"
}
