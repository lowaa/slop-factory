package daemon

import (
	"github.com/lowaa/slop-factory/slop-bot/internal/attention"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
)

// machineChecks runs doctor's checks on a schedule, keeping what fails for
// attention.
func (d *Daemon) machineChecks() lifecycle.Component {
	const name = "doctor"
	o := d.opts
	if o.Doctor == nil {
		return &lifecycle.Func{N: name}
	}
	d.checks = doctor.NewMonitor(&doctor.MonitorOptions{Check: o.Doctor, Clock: o.Clock, Logger: o.Logger})
	return &lifecycle.Periodic{N: name, Every: doctor.RecheckEvery, Clock: o.Clock, Logger: o.Logger, Run: d.checks.Tick}
}

// attention collects what needs the user from the daemon's stores, and from
// its checks when it runs them.
func (d *Daemon) attention(svc *ticketsvc.Service) *attention.Collector {
	src := &attention.Sources{Asks: d.state.Messages, Notices: d.state.Messages, Agents: d.state.Agents,
		Grants: d.state.MergeGrants, Tickets: svc}
	if d.checks != nil { // a nil *Monitor in the interface isn't nil
		src.Checks = d.checks
	}
	return attention.New(src)
}
