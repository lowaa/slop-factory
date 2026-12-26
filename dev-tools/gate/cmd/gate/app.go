// Command gate runs a heavy check once this machine has the cores and memory
// it needs. See dev-tools/gate/README.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/ledger"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/proc"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/queue"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/runlog"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/settings"
)

const (
	exitError = 1
	exitUsage = 2

	// heldEnv tells a gate inside a gate that its share is reserved already.
	heldEnv = "GATE_HELD"
	// heldNameEnv is the name that gate holds alone, or "".
	heldNameEnv = "GATE_HELD_NAME"
	// heldLightEnv and heldHeavyEnv are the name it shares, or "". They aren't
	// heldNameEnv, as an older gate inside would take that for held alone.
	heldLightEnv = "GATE_HELD_LIGHT_NAME"
	heldHeavyEnv = "GATE_HELD_HEAVY_NAME"

	measureEvery = 2 * time.Second
	killAfter    = 30 * time.Second
)

const usage = `Run a heavy check once this machine has the cores and memory it needs.

usage: gate [--cpus N] [--mem GB] [--expect MINUTES] [--hold NAME [--share light|heavy]] [--all] [--urgent] [--timeout MINUTES] COMMAND [ARG...]
       gate --status [-o json]
       gate --history [COMMAND [ARG...]]

`

// App is the command with what it uses of the machine.
type App struct {
	In, Out, Err *os.File
	Machine      *settings.Machine
	// Poll is how often a waiting run looks whether it may start.
	Poll time.Duration
	// Limits is how a run's memory is limited.
	Limits limits
}

// limits is a memcap.Host.
type limits interface {
	Available() error
	Enter() (*memcap.Scope, error)
}

type options struct {
	cpus, mem, expect, timeout float64
	all, urgent                bool
	status, history            bool
	hold                       string
	share                      queue.Share
	output                     string
	command                    []string
}

// gate is one invocation: its settings, and the files they name.
type gate struct {
	app      *App
	settings *settings.Settings
	ledger   *ledger.Ledger
	log      *runlog.Log
	stop     chan os.Signal
}

// Run executes args (without the program name) and returns the exit code.
func (a *App) Run(args []string) int {
	set, err := settings.Load(a.Machine)
	if err != nil {
		return a.fail(exitUsage, err)
	}
	opts, err := parse(args, set.Urgent, a.Err)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		return a.fail(exitUsage, err)
	case !opts.status && !opts.history && a.Machine.Getenv(heldEnv) != "":
		return a.nested(opts)
	}
	led, err := ledger.Open(set.Dir)
	if err != nil {
		return a.fail(exitError, err)
	}
	g := &gate{app: a, settings: set, ledger: led, log: &runlog.Log{Path: set.Log}}
	switch {
	case opts.status:
		err = g.status(opts.output == "json")
	case opts.history:
		err = g.history(opts.command)
	default:
		return g.run(opts)
	}
	if err != nil {
		return a.fail(exitError, err)
	}
	return 0
}

func (a *App) fail(code int, err error) int {
	_, _ = fmt.Fprintf(a.Err, "gate: %v\n", err)
	return code
}

func parse(args []string, urgent bool, out io.Writer) (*options, error) {
	o := &options{}
	flags := flag.NewFlagSet("gate", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // the caller prints the error, once
	flags.Float64Var(&o.cpus, "cpus", 0, "cores it needs (default: what its last runs used)")
	flags.Float64Var(&o.mem, "mem", 0, "memory it needs, in GB (default: what its last runs used)")
	flags.Float64Var(&o.expect, "expect", 0, "minutes it should take (default: what its last runs took). It isn't stopped after them")
	flags.Func("hold", "wait until no other run holds this `name`, such as gpu, and hold it for the run", o.setHold)
	flags.Func("share", "with --hold: let one other run hold the name too, if one of the two is `light` and the other heavy (default: hold it alone)", o.setShare)
	flags.BoolVar(&o.all, "all", false, "the whole machine: only for a run that must be alone, such as a benchmark")
	flags.BoolVar(&o.urgent, "urgent", urgent, "go ahead of other waiting runs: only for an urgent ticket. GATE_URGENT=1 does the same")
	flags.Float64Var(&o.timeout, "timeout", 120, "stop the run after this many `minutes`")
	flags.BoolVar(&o.status, "status", false, "show what is running and waiting")
	flags.BoolVar(&o.history, "history", false, "show the last day's waits, or what was learnt for a command")
	flags.StringVar(&o.output, "o", "text", "with --status, text or json")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprint(out, usage)
			flags.SetOutput(out)
			flags.PrintDefaults()
		}
		return nil, err
	}
	if err := positive(flags); err != nil {
		return nil, err
	}
	o.command = flags.Args()
	return o, o.check()
}

// setHold refuses what would leave a name out without a word.
func (o *options) setHold(name string) error {
	switch {
	case name == "":
		return errors.New("it needs a name")
	case o.hold != "":
		return errors.New("a run can hold only one name")
	}
	o.hold = name
	return nil
}

func (o *options) setShare(as string) error {
	share := queue.Share(as)
	if share != queue.Light && share != queue.Heavy {
		return errors.New("it is light or heavy")
	}
	o.share = share
	return nil
}

// positive is an error unless every number given is one that makes sense.
func positive(flags *flag.FlagSet) error {
	var err error
	flags.Visit(func(f *flag.Flag) {
		getter, ok := f.Value.(flag.Getter)
		if !ok {
			return
		}
		v, isNumber := getter.Get().(float64)
		if isNumber && (math.IsNaN(v) || math.IsInf(v, 0) || v <= 0) {
			err = fmt.Errorf("--%s must be more than 0", f.Name)
		}
	})
	return err
}

func (o *options) check() error {
	switch {
	case o.status && (o.history || len(o.command) > 0):
		return errors.New("--status takes no command")
	case o.output != "text" && (o.output != "json" || !o.status):
		return errors.New("-o is text, or json with --status")
	case o.share != queue.Alone && o.hold == "":
		return errors.New("--share needs --hold: it says how the run holds that name")
	case !o.status && !o.history && len(o.command) == 0:
		return errors.New("no command (gate --help shows the options)")
	}
	return nil
}

// nested is a gate inside a gate. It can't wait for a name: its share is
// reserved already, and the name's holder may be waiting for cores.
func (a *App) nested(o *options) int {
	if o.hold == "" || o.hold == a.Machine.Getenv(heldNameEnv) {
		return a.become(o.command)
	}
	light, heavy := o.hold == a.Machine.Getenv(heldLightEnv), o.hold == a.Machine.Getenv(heldHeavyEnv)
	switch {
	case light && o.share == queue.Light, heavy && o.share == queue.Heavy:
		return a.become(o.command)
	case light || heavy:
		return a.fail(exitUsage, fmt.Errorf("the gate this runs in shares %s in another way: give both the same --share, or neither", o.hold))
	}
	return a.fail(exitUsage, fmt.Errorf("the gate this runs in doesn't hold %s: give --hold %s to that one", o.hold, o.hold))
}

// heldEnviron is what a gate inside this run is told.
func (o *options) heldEnviron() []string {
	names := map[queue.Share]string{o.share: o.hold}
	return []string{
		heldEnv + "=1", heldNameEnv + "=" + names[queue.Alone],
		heldLightEnv + "=" + names[queue.Light], heldHeavyEnv + "=" + names[queue.Heavy],
	}
}

// become runs a nested gate's command in its place.
func (a *App) become(command []string) int {
	path, err := exec.LookPath(command[0])
	if err == nil {
		err = syscall.Exec(path, command, os.Environ()) // #nosec G204 G702 -- running a command is what gate is for
	}
	return a.fail(proc.NotStarted, err)
}

// here is the directory without symbolic links, as the script logs it.
func here() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(dir)
}

func (g *gate) learnt(dir, command string) *runlog.Learnt {
	runs, err := g.log.Runs()
	if err != nil {
		// Worth a warning, not the run: the defaults still work.
		_ = g.app.fail(0, err)
	}
	return runlog.Learn(runs, runlog.JobOf(dir, command), g.settings.Default)
}

// request is what the run asks for: the options, else what was learnt.
func (g *gate) request(o *options, dir, command string) *ledger.Request {
	learnt, budget := g.learnt(dir, command), g.settings.Rules.Budget
	q := &ledger.Request{Need: learnt.Need, Length: learnt.Length, Hold: o.hold, Share: o.share, Urgent: o.urgent, Dir: dir, Command: command}
	if o.all {
		q.Need = budget
	}
	if o.cpus > 0 {
		q.Need.CPUs = o.cpus
	}
	if o.mem > 0 {
		q.Need.MemGB = o.mem
	}
	if o.expect > 0 {
		q.Length = minutes(o.expect)
	}
	// A run bigger than the machine's share gets all of it, rather than
	// never starting.
	q.Need.CPUs, q.Need.MemGB = min(q.Need.CPUs, budget.CPUs), min(q.Need.MemGB, budget.MemGB)
	return q
}

func (g *gate) run(o *options) int {
	// Before it waits, perhaps for an hour, for a command that isn't there.
	if _, err := exec.LookPath(o.command[0]); err != nil {
		return g.app.fail(proc.NotStarted, err)
	}
	dir, err := here()
	if err != nil {
		return g.app.fail(exitError, err)
	}
	command := runlog.Command(strings.Join(o.command, " "))
	// Before it joins the line: this may start gate again.
	scope := g.scope()
	request := g.request(o, dir, command)

	g.stop = make(chan os.Signal, 1)
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		// One that is ignored, as under nohup, stays so.
		if !signal.Ignored(sig) {
			signal.Notify(g.stop, sig)
		}
	}
	defer signal.Stop(g.stop)

	queued := time.Now()
	place, err := g.ledger.Join(request)
	if err != nil {
		return g.app.fail(exitError, err)
	}
	sig, err := g.wait(place, request)
	if err != nil || sig != nil {
		err = errors.Join(err, place.Release())
		if err != nil {
			return g.app.fail(exitError, err)
		}
		return proc.Signalled(sig)
	}
	limitGB := g.settings.Cap.Of(request.Need.MemGB, g.settings.Rules.Budget.MemGB)
	group := g.group(scope, limitGB)
	if group != nil {
		defer func() { _ = group.Close() }()
	}
	started := time.Now()
	outcome := (&proc.Runner{
		Command: o.command, Env: append(os.Environ(), o.heldEnviron()...),
		In: g.app.In, Out: g.app.Out, Err: g.app.Err, Warn: g.app.Err,
		Limit: minutes(o.timeout), Grace: killAfter, Stop: g.stop,
		Measure: proc.TreeGB, MeasureEvery: measureEvery, Group: group,
	}).Run()
	ended := time.Now()
	if outcome.OutOfMemory {
		_, _ = fmt.Fprintf(g.app.Err, "gate: stopped for memory: it reached its limit of %.3g GB, having reserved %.3g GB. If it needs more, give --mem: %s\n",
			limitGB, request.Need.MemGB, command)
	}
	err = errors.Join(place.Release(), g.log.Append(&runlog.Run{
		At: ended.UTC().Format("2006-01-02T15:04:05-07:00"), Dir: dir, Command: command,
		Waited: started.Sub(queued).Seconds(), Ran: ended.Sub(started).Seconds(),
		CPU: outcome.CPU.Seconds(), PeakGB: outcome.PeakGB,
		CPUs: request.Need.CPUs, MemGB: request.Need.MemGB, Hold: request.Hold, Share: request.Share,
		Exit: outcome.Code, TimedOut: outcome.TimedOut,
	}))
	if err != nil {
		// The command's own exit code still says how it went.
		_ = g.app.fail(0, err)
	}
	return outcome.Code
}

// scope is where the run's limit can be set, or nil where there is none.
func (g *gate) scope() *memcap.Scope {
	if g.settings.Cap.Factor == 0 {
		return nil
	}
	scope, err := g.app.Limits.Enter()
	if err != nil {
		g.unlimited(err)
		return nil
	}
	return scope
}

func (g *gate) group(scope *memcap.Scope, gb float64) *memcap.Group {
	if scope == nil {
		return nil
	}
	group, err := scope.Limit(gb)
	if err != nil {
		g.unlimited(err)
		return nil
	}
	return group
}

// unlimited warns: a run without a limit is better than none.
func (g *gate) unlimited(err error) {
	_ = g.app.fail(0, fmt.Errorf("this run has no memory limit: %w", err))
}

// wait returns once the place's share is reserved, or a signal ends the wait.
func (g *gate) wait(place *ledger.Place, request *ledger.Request) (os.Signal, error) {
	poll := time.NewTicker(g.app.Poll)
	defer poll.Stop()
	for announced := false; ; {
		started, err := place.TryStart(&g.settings.Rules)
		if started || err != nil {
			return nil, err
		}
		if !announced {
			if err := g.announce(request); err != nil {
				return nil, err
			}
			announced = true
		}
		select {
		case <-poll.C:
		case sig := <-g.stop:
			return sig, nil
		}
	}
}

func (g *gate) announce(request *ledger.Request) error {
	entries, err := g.ledger.Entries()
	if err != nil {
		return err
	}
	var busy []string
	for _, e := range queue.Running(entries) {
		busy = append(busy, fmt.Sprintf("%s (%s)", e.Note, share(e)))
	}
	if len(busy) == 0 {
		busy = []string{"nothing, others are ahead"}
	}
	wanted := request.Need.String()
	if request.Hold != "" {
		wanted += ", " + named(request.Hold, request.Share)
	}
	_, _ = fmt.Fprintf(g.app.Err, "gate: waiting for %s. Running: %s\n", wanted, strings.Join(busy, "; "))
	return nil
}

func minutes(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }
