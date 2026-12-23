package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/statusview"
)

// cordonCmd, drainCmd and uncordonCmd are the user's: an agent must not be
// able to stop, or restart, its host's work.
func (a *app) cordonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cordon",
		Short: "Start no new tickets on this host; its agents carry on",
		Long: "Start no new tickets on this host, urgent ones included. The agents it has carry on as normal: they are " +
			"nudged, messaged and resumed as before. It lasts through a restart, until `slop-bot uncordon`. " +
			"On a host that is draining it changes nothing: the drain stays.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := call(a, cmd, api.CordonRoute, nil)
			if err != nil {
				return err
			}
			return a.emit(cmd, localChange(out), func(w io.Writer) error {
				o := &errWriter{w: w}
				if out.Host.State != api.HostCordoned {
					o.printf("this host is being drained, which starts no new tickets either: the drain stays in place\n")
				}
				writeHost(o, &out.Host, a.clock().Now())
				return o.err
			})
		},
	}
}

func (a *app) uncordonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uncordon",
		Short: "Put this host back in service after `cordon` or `drain`",
		Long: "Lift a cordon or a drain. Agents a drain paused take slots again as their messages and turns need them, " +
			"within the usual limits and ahead of new tickets.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := call(a, cmd, api.UncordonRoute, nil)
			if err != nil {
				return err
			}
			return a.emit(cmd, localChange(out), func(w io.Writer) error {
				what := "this host is back in service"
				if !out.Changed {
					what = "this host is in service already"
				}
				_, err := fmt.Fprintln(w, what)
				return err
			})
		},
	}
}

func (a *app) drainCmd() *cobra.Command {
	var wait, move, wip bool
	var timeout time.Duration
	c := &cobra.Command{
		Use:   "drain",
		Short: "Pause every agent as its turn ends, so this host can be switched off",
		Long: "Start nothing on this host, and pause each agent when its turn ends: its process stops, and its conversation, " +
			"worktree and ticket are kept. Messages wait for it. With no agent left running the host is drained, and safe to " +
			"switch off; it comes back drained, until `slop-bot uncordon`.\n\n" +
			"It returns at once and shows who is still working; --wait stays until the host is drained. --timeout interrupts " +
			"the turns still running after that long, and their agents pick them up after the uncordon. A person attached to " +
			"an agent is never interrupted: the drain waits for them. Run it again to add a timeout to a drain under way.\n\n" +
			"--move is for a host that stays off: once it is drained, each paused agent's ticket goes to whichever other host " +
			"sharing its tickets can work it, as `slop-bot ticket move --off-host` does. One whose work would be lost stays, " +
			"and is listed with why; run it again once that is dealt with.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("timeout") && timeout < time.Millisecond {
				return withExit(exitUsage, errors.New("drain: --timeout must be more than zero"))
			}
			if wip && !move {
				return withExit(exitUsage, errors.New("drain: --wip goes with --move"))
			}
			out, err := call(a, cmd, api.DrainRoute, &api.HostDrain{TimeoutMS: timeout.Milliseconds()})
			if err != nil {
				return err
			}
			if move {
				return a.drainAndMove(cmd, wip)
			}
			if wait {
				return a.awaitDrained(cmd, a.emitDrained)
			}
			return a.emit(cmd, localChange(out), func(w io.Writer) error {
				o := &errWriter{w: w}
				writeHost(o, &out.Host, a.clock().Now())
				return o.err
			})
		},
	}
	c.Flags().BoolVar(&wait, "wait", false, "wait until the host is drained, showing who is still working")
	c.Flags().BoolVar(&move, "move", false, "wait until the host is drained, then let its tickets go to other hosts")
	c.Flags().BoolVar(&wip, "wip", false, "with --move: commit uncommitted work and push it too")
	c.Flags().DurationVar(&timeout, "timeout", 0, "interrupt the turns still running after this long, e.g. 10m")
	return c
}

// emitDrained is the answer of a wait for a drain.
func (a *app) emitDrained(cmd *cobra.Command, st *api.Status) error {
	return a.emit(cmd, localChange(&api.HostChange{Host: *st.Host, Changed: true}), func(w io.Writer) error {
		o := &errWriter{w: w}
		writeHost(o, st.Host, a.clock().Now())
		return o.err
	})
}

// drainMoves is `drain --move`'s answer: what became of each ticket.
type drainMoves struct {
	Moved  []movedOff  `json:"moved"`
	Stayed []stayedOff `json:"stayed"`
}

type movedOff struct {
	Ticket string `json:"ticket"`
	*api.MovedOffHost
}

type stayedOff struct {
	Ticket string `json:"ticket"`
	Why    string `json:"why"`
}

// drainAndMove waits for the drain, then moves the tickets of the agents it
// paused, one at a time. One that stays doesn't keep the rest.
func (a *app) drainAndMove(cmd *cobra.Command, wip bool) error {
	var paused []string
	err := a.awaitDrained(cmd, func(_ *cobra.Command, st *api.Status) error {
		for i := range st.Agents {
			if st.Agents[i].Drain == api.DrainPaused {
				paused = append(paused, st.Agents[i].Ticket)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	out := &drainMoves{Moved: []movedOff{}, Stayed: []stayedOff{}}
	for _, id := range paused {
		m, err := call(a, cmd, api.MoveOffHostRoute, &api.MoveOffHost{WIP: wip}, control.Params(id))
		if err != nil {
			if cmd.Context().Err() != nil {
				return err
			}
			out.Stayed = append(out.Stayed, stayedOff{Ticket: id, Why: err.Error()})
			continue
		}
		out.Moved = append(out.Moved, movedOff{Ticket: id, MovedOffHost: m})
	}
	err = a.emit(cmd, out, func(w io.Writer) error {
		o := &errWriter{w: w}
		if len(paused) == 0 {
			o.printf("this host is drained, and has no tickets to move\n")
		}
		for _, m := range out.Moved {
			o.printf("%s\n", movedOffText(m.Ticket, m.MovedOffHost))
		}
		for _, s := range out.Stayed {
			o.printf("ticket %s stays: %s\n", s.Ticket, s.Why)
		}
		return o.err
	})
	if err == nil && len(out.Stayed) > 0 {
		err = fmt.Errorf("drain: %d of %d tickets stay on this host", len(out.Stayed), len(paused))
	}
	return err
}

// awaitDrained shows who the drain waits for, each time that changes, until
// the host is drained, and hands drained the status that says so. It carries
// on through a daemon restart, as the drain does.
func (a *app) awaitDrained(cmd *cobra.Command, drained func(*cobra.Command, *api.Status) error) error {
	client, err := a.client()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(cmd.Context())
	defer stop(nil)
	w := &drainWatch{app: a, cmd: cmd, stop: stop, drained: drained}
	err = (&statusFeed{client: client, clock: a.deps.Clock}).Run(ctx, func(m tea.Msg) {
		w.show(m.(statusview.SnapshotMsg).Status)
	})
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errDrained):
		return nil
	case cause != nil:
		return cause
	}
	return err
}

// errDrained ends a wait that got what it waited for.
var errDrained = errors.New("the host is drained")

// drainWatch is `drain --wait`'s output.
type drainWatch struct {
	app  *app
	cmd  *cobra.Command
	stop context.CancelCauseFunc
	// drained takes the status that says the host is.
	drained func(*cobra.Command, *api.Status) error

	// mu is for the feed, which can send a reconnect's snapshot while an
	// event's is under way.
	mu   sync.Mutex
	over bool
	// shown is who was waited for when last written.
	shown string
}

func (d *drainWatch) show(st *api.Status) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h := st.Host
	switch {
	case d.over:
	case h == nil || h.State == api.HostCordoned:
		d.end(errors.New("drain: the drain was lifted (slop-bot uncordon) before this host was drained"))
	case h.State == api.HostDrained:
		err := d.drained(d.cmd, st)
		if err == nil {
			err = errDrained
		}
		d.end(err)
	case waitingFor(h) != d.shown:
		d.shown = waitingFor(h)
		// Progress, not the answer: --json prints that alone.
		o := &errWriter{w: d.cmd.ErrOrStderr()}
		writeHost(o, h, d.app.clock().Now())
		if o.err != nil {
			d.end(o.err)
		}
	}
}

func (d *drainWatch) end(why error) {
	d.over = true
	d.stop(why)
}

// waitingFor is who a drain waits for and why, without how long.
func waitingFor(h *api.Host) string {
	var b strings.Builder
	for _, l := range h.Left {
		fmt.Fprintf(&b, "%s %s %s\n", l.Ticket, l.Agent, l.Doing)
	}
	b.WriteString(h.Deadline.String())
	return b.String()
}

// writeHost is the host's state, and who a drain waits for.
func writeHost(o *errWriter, h *api.Host, now time.Time) {
	o.printf("%s\n", statusview.Host(h, now))
	for i := range h.Left {
		o.printf("  %s\n", statusview.HostAgent(&h.Left[i], now))
	}
}

// localChange is c with its times, sent in UTC, as the user reads them.
func localChange(c *api.HostChange) *api.HostChange {
	localHost(&c.Host)
	return c
}

func localHost(h *api.Host) {
	for _, t := range []*time.Time{&h.Since, &h.Deadline} {
		if !t.IsZero() {
			*t = t.Local()
		}
	}
	for i := range h.Left {
		if s := &h.Left[i].Since; !s.IsZero() {
			*s = s.Local()
		}
	}
}
