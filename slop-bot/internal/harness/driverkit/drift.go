package driverkit

import (
	"fmt"
	"log/slog"

	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/versions"
)

// driftWarnAt is how much a session sees that its driver can't read before
// it warns that the harness may have changed, and again at ten times as
// many: a renamed turn end would leave every turn running, and nothing
// else would say why.
const driftWarnAt = 20

// DriftOptions configure a Drift.
type DriftOptions struct {
	Harness string
	// Unit names what Count counts, plural: "lines", "hooks".
	Unit string
	// Tested is the harness's tested range; the zero Range checks nothing.
	Tested versions.Range
	Logger *slog.Logger
	Clock  clock.Clock
}

// Drift watches one session for signs that its harness has changed under
// its driver: a version outside the tested range, and input the driver
// can't read. Each returns the Warning to queue, if any, for the owner to
// queue in the step that observed it.
//
// Like Turns, Drift has no lock of its own: its owner's guards it.
type Drift struct {
	opts      *DriftOptions
	count     int
	warnAt    int
	versioned bool
}

// NewDrift starts with nothing seen.
func NewDrift(opts *DriftOptions) *Drift {
	o := *opts
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	o.Clock = clock.Or(o.Clock)
	return &Drift{opts: &o, warnAt: driftWarnAt}
}

// Version checks the harness's version against the tested range, once a
// session: a harness may repeat it.
func (d *Drift) Version(v string) []harness.Event {
	if d.versioned {
		return nil
	}
	d.versioned = true
	tested := d.opts.Tested
	if tested == (versions.Range{}) || tested.Contains(v) {
		d.opts.Logger.Info("driverkit: harness version", "harness", d.opts.Harness, "version", v)
		return nil
	}
	return d.Warn(fmt.Sprintf("%s %s is outside the tested range (%s): its protocol may have changed", d.opts.Harness, v, tested))
}

// Count counts one thing the driver couldn't read, described by last, and
// warns at each threshold.
func (d *Drift) Count(last string) []harness.Event {
	d.count++
	if d.count < d.warnAt {
		return nil
	}
	d.warnAt *= 10
	return d.Warn(fmt.Sprintf("%d %s from %s this session were unknown or undecodable, the last %s: its protocol may have changed",
		d.count, d.opts.Unit, d.opts.Harness, last))
}

// Warn is text as a Warning, logged: for a sign of drift the driver
// judges on its own, such as a screen it can't read for too long.
func (d *Drift) Warn(text string) []harness.Event {
	d.opts.Logger.Warn("driverkit: "+text, "harness", d.opts.Harness)
	return []harness.Event{{Kind: harness.Warning, At: d.opts.Clock.Now(), Text: text}}
}
