package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	servicekit "github.com/lowaa/go-service-kit"
	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/upgrade"
)

// defaultHealthWait is how long, after the restart, the daemon has to
// answer `health` as the new build: it resumes its agents as it starts, but
// listens before it does.
const defaultHealthWait = 2 * time.Minute

type upgradeFlags struct {
	ref, repo, binary      string
	noRestart, now, dryRun bool
}

func (a *app) upgradeCmd() *cobra.Command {
	f := &upgradeFlags{}
	cmd := &cobra.Command{
		Use:   "upgrade-build",
		Short: "Build slop-bot from source, replace this binary, and restart the service",
		Long: "Fetch --ref into a sparse checkout under $XDG_CACHE_HOME/slop-bot/src, build it with the " +
			"go on PATH, check the new binary runs, and replace the binary, keeping the old one as " +
			"<binary>.prev and a copy of each database as <db>.prev, for the rollback it prints. If the " +
			"service runs that binary and is running, it is stopped for the copy and started on the new " +
			"build, and upgrade-build waits for the daemon to answer as it. Refuses to restart while an " +
			"agent the restart would interrupt is in a turn, unless --now: one whose session outlives " +
			"the daemon runs on through it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := &upgradeRun{a: a, cmd: cmd, f: f, out: &errWriter{w: cmd.OutOrStdout()}}
			return r.run(cmd.Context())
		},
	}
	cmd.Flags().StringVar(&f.ref, "ref", upgrade.DefaultRef, "the branch, tag or full commit sha to build")
	cmd.Flags().StringVar(&f.repo, "repo", upgrade.DefaultRepo, "the repository to fetch it from: https://, ssh:// or file://")
	cmd.Flags().StringVar(&f.binary, "binary", "",
		"the slop-bot binary to replace (default: the one the installed service runs, else this one)")
	cmd.Flags().BoolVar(&f.noRestart, "no-restart", false, "replace the binary but leave the service running the old one")
	cmd.Flags().BoolVar(&f.now, "now", false, "restart even while agents whose harness can't outlive a restart are in a turn, interrupting them")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "check the tools and say what would be done, changing nothing")
	return cmd
}

// upgradeRun is one upgrade-build.
type upgradeRun struct {
	a   *app
	cmd *cobra.Command
	f   *upgradeFlags
	out *errWriter
	m   *service.Manager
	// target is the binary replaced; restart says why or why not the
	// service is restarted after.
	target  string
	restart bool
	why     string
	// serviceRuns is whether the installed service runs target, so whether
	// a rollback stops and starts it.
	serviceRuns bool
	// dbs are the snapshots of the databases target's daemon uses.
	dbs []*upgrade.Snapshot
}

func (r *upgradeRun) run(ctx context.Context) error {
	// Advisory, as the agent/user split is: an agent that unset its token
	// could run it, but no briefing tells one to.
	if r.a.deps.Token != "" {
		return withExit(exitNoPerm, errors.New("upgrade-build is the user's command: agents can't run it"))
	}
	if err := upgrade.CheckRepo(r.f.repo); err != nil {
		return withExit(exitUsage, err)
	}
	if err := upgrade.CheckRef(r.f.ref); err != nil {
		return withExit(exitUsage, err)
	}
	p, err := r.a.paths()
	if err != nil {
		return err
	}
	if r.m, err = r.a.newManager(p, "", "", r.cmd.ErrOrStderr()); err != nil {
		return err
	}
	b, err := r.a.newUpgrader(p)
	if err != nil {
		return err
	}
	tools, err := b.Preflight(ctx)
	if err != nil {
		return err
	}
	if err := r.plan(ctx); err != nil {
		return err
	}
	r.out.printf("source:  %s at %s, checked out in %s\n", r.f.repo, r.f.ref, b.Source())
	r.out.printf("tools:   git %s, %s (go %s; the source's go.work may pick a newer one)\n",
		tools.GitVersion, tools.Go, tools.GoVersion)
	r.out.printf("binary:  %s\n", r.target)
	r.out.printf("restart: %s\n", r.why)
	for _, s := range r.dbs {
		if s.Prev == "" {
			r.out.printf("db:      %s doesn't exist yet: nothing to copy\n", s.DB)
		} else {
			r.out.printf("db:      %s, copied to %s before the binary is replaced\n", s.DB, s.Prev)
		}
	}
	if r.f.dryRun || r.out.err != nil {
		return r.out.err
	}
	return r.upgrade(ctx, b)
}

// plan picks the binary to replace and decides whether to restart.
func (r *upgradeRun) plan(ctx context.Context) error {
	running, err := r.m.InstalledBinary()
	installed := err == nil
	if err != nil && !errors.Is(err, servicekit.ErrNotInstalled) {
		return err
	}
	switch r.target = r.f.binary; {
	case r.target != "":
	case installed:
		r.target = running
	default:
		if r.target, err = r.a.deps.FindBinary(); err != nil {
			return fmt.Errorf("finding the slop-bot binary: %w", err)
		}
	}
	r.serviceRuns = installed && samePath(r.target, running)
	if err := r.planSnapshots(); err != nil {
		return err
	}
	switch {
	case !installed:
		r.why = "no: the service isn't installed"
	case r.f.noRestart:
		// Before asking the service manager: --no-restart works where it
		// doesn't answer.
		r.why = "no: --no-restart"
	case !samePath(r.target, running):
		r.why = fmt.Sprintf("no: the service runs %s, not this binary", running)
	default:
		st, err := r.m.Status(ctx)
		if err != nil {
			return err
		}
		if !st.Running {
			r.why = fmt.Sprintf("no: the service isn't running (%s)", st.State)
			return nil
		}
		r.restart = true
		r.why = "yes: agents whose sessions outlive the daemon run on and are taken back; the others are stopped and resumed by their conversation id"
		return r.checkIdle(ctx)
	}
	return nil
}

// planSnapshots picks the databases to copy: those of the daemon the
// service runs, when it runs target, else this shell's.
func (r *upgradeRun) planSnapshots() error {
	p, err := r.a.paths()
	if err != nil {
		return err
	}
	if r.serviceRuns {
		if p, err = service.ServicePaths(r.m); err != nil {
			return fmt.Errorf("finding the service's databases: %w", err)
		}
	}
	r.dbs, err = upgrade.PlanSnapshots([]string{p.StateDB(), p.TicketsDB(), p.GitHubDB(), p.ArtifactsDB(), p.ConversationsDB()})
	return err
}

// busyStates are an agent in a turn, or a person in its TUI: a restart
// interrupts either.
var busyStates = map[string]bool{
	string(state.StateStarting): true, string(state.StateRefining): true,
	string(state.StateWorking): true, string(state.StateAttached): true,
}

// outlives is an agent a restart doesn't interrupt: its session runs on
// through it, mid-turn or asking permission, and the next daemon takes it
// back. Not one starting (its session may not be there to take back yet),
// nor one handed over to a person.
func outlives(ag *api.AgentStatus) bool {
	return ag.OutlivesRestart && ag.State != string(state.StateStarting) && ag.State != string(state.StateAttached)
}

// checkIdle refuses a restart while agents are busy, unless --now.
func (r *upgradeRun) checkIdle(ctx context.Context) error {
	busy, err := r.busyAgents(ctx)
	if err != nil {
		if r.f.now {
			return nil
		}
		return fmt.Errorf("can't tell whether agents are in a turn (%w); pass --now to restart anyway, "+
			"or --no-restart", err)
	}
	if len(busy) == 0 {
		return nil
	}
	if r.f.now {
		r.why += "; --now: interrupting " + strings.Join(busy, ", ")
		return nil
	}
	return fmt.Errorf("not upgrading: a restart would interrupt %s; wait for them, or pass --now to interrupt "+
		"them, or --no-restart to replace the binary and restart later", strings.Join(busy, ", "))
}

func (r *upgradeRun) busyAgents(ctx context.Context) ([]string, error) {
	c, err := r.a.client()
	if err != nil {
		return nil, err
	}
	st, err := control.Call(ctx, c, api.StatusRoute, nil)
	if err != nil {
		return nil, err
	}
	asks, err := control.Call(ctx, c, api.AsksRoute, nil)
	if err != nil {
		return nil, err
	}
	// waiting_user mid-turn: a restart would cut the turn short and drop
	// the request.
	asking := map[string]bool{}
	for _, q := range *asks {
		if q.Permission != nil {
			asking[q.Agent] = true
		}
	}
	var busy []string
	for _, ag := range st.Agents {
		if (busyStates[ag.State] || asking[ag.ID]) && ag.ParkedAt == nil && !outlives(&ag) {
			busy = append(busy, fmt.Sprintf("agent %s (ticket %s, %s)", ag.ID, ag.Ticket, ag.State))
		}
	}
	return busy, nil
}

func (r *upgradeRun) upgrade(ctx context.Context, b *upgrade.Builder) error {
	lock, err := b.Lock()
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	stage, err := upgrade.NewStage(r.target, b.BinaryName())
	if err != nil {
		return err
	}
	defer func() { _ = stage.Close() }()
	r.out.printf("fetching %s...\n", r.f.ref)
	co, err := b.Checkout(ctx, r.f.repo, r.f.ref)
	if err != nil {
		return err
	}
	r.out.printf("building %s (commit %s, modules %s)...\n", co.Version, co.Commit, strings.Join(co.Modules, ", "))
	gv, err := b.Build(ctx, co, stage)
	if err != nil {
		return err
	}
	r.out.printf("built with go %s; the new binary answers `version` as %s\n", gv, co.Version)
	// Checked again unless --now: the build took a while, and a turn may
	// have started since. A refusal still replaces the binary, for a
	// restart later.
	var refused error
	if r.restart && !r.f.now {
		refused = r.checkIdle(ctx)
	}
	if r.restart && refused == nil {
		return r.restartService(ctx, co.Version, stage)
	}
	rb, err := r.swap(ctx, co.Version, stage)
	if err != nil {
		return errors.Join(refused, err)
	}
	r.printRollback(rb)
	switch {
	case refused != nil:
		r.out.printf("not restarted: the new binary is in place, and the daemon runs the old one until: " +
			"slop-bot service restart\n")
		return refused
	case r.f.noRestart:
		r.out.printf("the daemon runs the old build until: slop-bot service restart\n")
	}
	return r.out.err
}

// swap copies the databases, then replaces the binary: the copies are
// taken first, so a binary that could migrate them is never in place
// without them.
func (r *upgradeRun) swap(ctx context.Context, version string, stage *upgrade.Stage) (*upgrade.Rollback, error) {
	if err := upgrade.TakeSnapshots(ctx, r.dbs); err != nil {
		return nil, fmt.Errorf("%w; %s is unchanged", err, stage.Target)
	}
	rep, err := stage.Install()
	if err != nil {
		return nil, err
	}
	r.out.printf("replaced %s with %s; the old binary is %s\n", rep.Target, version, rep.Prev)
	return &upgrade.Rollback{Binary: rep, DBs: r.dbs, Service: r.serviceRuns}, nil
}

// printRollback says how to undo the upgrade, and what undoing it loses.
func (r *upgradeRun) printRollback(rb *upgrade.Rollback) {
	r.out.printf("to roll back (the databases return to their copies from this upgrade; anything written to "+
		"them since is kept beside them as <db>%s, not carried back):\n  %s\n",
		upgrade.RolledBackSuffix, strings.Join(rb.Steps(), " &&\n  "))
	if !rb.Service {
		r.out.printf("stop any slop-bot daemon using these databases before rolling back\n")
	}
}

// restartService stops the daemon, copies its databases while nothing
// writes to them, swaps the binary, starts the daemon on the new build and
// waits for it to answer as that build. Until the swap, a failure starts
// the old build again. After it, a failure isn't rolled back: the old
// binary may fail the same way (a config the daemon refuses, the service
// manager down), and swapping binaries under a service that is mid-start
// would hide the cause. It says how instead.
func (r *upgradeRun) restartService(ctx context.Context, version string, stage *upgrade.Stage) error {
	r.out.printf("stopping the service: agents whose sessions outlive it run on, for the new daemon to take back; " +
		"the others stop, and are resumed by their conversation id...\n")
	if err := r.m.Stop(ctx); err != nil {
		return fmt.Errorf("stopping the service, so %s is unchanged: %w", stage.Target, err)
	}
	rb, err := r.swap(ctx, version, stage)
	if err != nil {
		if serr := r.m.Start(ctx); serr != nil {
			return errors.Join(err, fmt.Errorf("starting the service again on the old build: %w", serr))
		}
		r.out.printf("the service is running the old build again\n")
		return err
	}
	r.out.printf("starting the service on %s...\n", version)
	if err := r.m.Start(ctx); err != nil {
		r.out.printf("the start failed\n")
		r.printRollback(rb)
		return fmt.Errorf("starting the service: %w", err)
	}
	h, err := r.awaitDaemon(ctx, version)
	if err != nil {
		r.out.printf("the daemon didn't come back as %s; check `slop-bot service status` and its log (%s)\n",
			version, r.logsAt())
		r.printRollback(rb)
		return err
	}
	r.out.printf("daemon %s running (pid %d)\n", h.Version, h.PID)
	r.printRollback(rb)
	return r.out.err
}

func (r *upgradeRun) logsAt() string {
	p, err := r.a.paths()
	if err != nil {
		return "the service's log"
	}
	return service.LogsAt(r.a.deps.Env.OS, p.LogDir())
}

// awaitDaemon waits until the daemon answers health as version. An old
// daemon still stopping answers as the old build, and is waited out.
func (r *upgradeRun) awaitDaemon(ctx context.Context, version string) (*api.Health, error) {
	c, err := r.a.client()
	if err != nil {
		return nil, err
	}
	wait := r.a.deps.healthWait
	if wait == 0 {
		wait = defaultHealthWait
	}
	return r.a.waitHealth(ctx, c, wait, func(h *api.Health) error {
		if h.Version != version {
			return fmt.Errorf("the daemon answers as %s, not %s", h.Version, version)
		}
		return nil
	})
}

func (a *app) waitHealth(ctx context.Context, c *control.Client, wait time.Duration, check func(*api.Health) error) (*api.Health, error) {
	clk := a.clock()
	deadline := clk.Now().Add(wait)
	every := retryEvery
	for {
		h, last := healthWithin(ctx, c, deadline.Sub(clk.Now()))
		if last == nil {
			if last = check(h); last == nil {
				return h, nil
			}
		}
		if !clk.Now().Before(deadline) {
			return nil, fmt.Errorf("after %s: %w", wait, last)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-clk.After(min(every, deadline.Sub(clk.Now()))):
		}
		every = min(2*every, retryMax)
	}
}

// minHealthCall is the least a health call is given, however little of
// the wait is left: enough for a daemon that is up to answer.
const minHealthCall = time.Second

// healthWithin asks for health, bounded by what is left of the wait rather
// than the client's own 30 seconds, so a stalled daemon can't stretch it.
func healthWithin(ctx context.Context, c *control.Client, left time.Duration) (*api.Health, error) {
	ctx, cancel := context.WithTimeout(ctx, max(left, minHealthCall))
	defer cancel()
	return control.Call(ctx, c, api.HealthRoute, nil)
}

// newUpgrader builds the Builder over the real git and go; tests adjust its
// options through deps.upgradeOptions.
func (a *app) newUpgrader(p *paths.Paths) (*upgrade.Builder, error) {
	// A first clone over a slow link can outlast gitx's default bound.
	git, err := gitx.New(&gitx.Options{Bin: "git", Env: upgrade.GitEnv(os.Environ()),
		CommandTimeout: upgrade.DefaultBuildTimeout, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return nil, fmt.Errorf("upgrade-build fetches the source with git: %w", err)
	}
	o := &upgrade.Options{
		Git: git, Runner: execx.Exec{Timeout: upgrade.DefaultBuildTimeout}, Env: os.Environ(),
		Dir: p.Cache.Path, UID: a.deps.Env.UID, Layout: upgrade.SlopBot(),
		Logger: slog.New(slog.NewTextHandler(a.deps.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	if a.deps.upgradeOptions != nil {
		a.deps.upgradeOptions(o)
	}
	return upgrade.New(o)
}

// samePath reports whether a and b name the same path once symlinks are
// resolved: what replacing a changes for b. Not os.SameFile: a hard link is
// the same file, but the rename that replaces one leaves the other on the
// old binary.
func samePath(a, b string) bool {
	ra, aerr := resolve(a)
	rb, berr := resolve(b)
	return aerr == nil && berr == nil && ra == rb
}

func resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
