// Package daemon assembles slop-bot's long-running process from its
// components and runs it until told to stop.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/harness/registry"
	"github.com/lowaa/slop-factory/harness/sessionhost"
	"github.com/lowaa/slop-factory/harness/tuidriver"
	"github.com/lowaa/slop-factory/slop-bot/internal/agents"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/artifact"
	"github.com/lowaa/slop-factory/slop-bot/internal/branchnames"
	"github.com/lowaa/slop-factory/slop-bot/internal/briefing"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/debt"
	"github.com/lowaa/slop-factory/slop-bot/internal/doctor"
	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge/forges"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubhook"
	"github.com/lowaa/slop-factory/slop-bot/internal/githubwatch"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/lifecycle"
	"github.com/lowaa/slop-factory/slop-bot/internal/liveconfig"
	"github.com/lowaa/slop-factory/slop-bot/internal/mergeguard"
	"github.com/lowaa/slop-factory/slop-bot/internal/orchestrator"
	"github.com/lowaa/slop-factory/slop-bot/internal/paths"
	"github.com/lowaa/slop-factory/slop-bot/internal/retention"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/sharing"
	"github.com/lowaa/slop-factory/slop-bot/internal/shutdown"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/teamflow"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/backends"
	"github.com/lowaa/slop-factory/slop-bot/internal/ticketsvc"
	"github.com/lowaa/slop-factory/slop-bot/internal/transcript/store"
	"github.com/lowaa/slop-factory/slop-bot/internal/triggers"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/chat"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/management"
	"github.com/lowaa/slop-factory/slop-bot/internal/webapi/reads"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// StopTimeout bounds the components' Stop (shutdown.Drain). The whole stop
// can take shutdown.Worst, from which the service unit's stop timeout is
// derived, so the supervisor never kills a daemon that is still draining.
const StopTimeout = shutdown.Drain

// Options are the daemon's inputs.
type Options struct {
	ConfigFile string
	Config     *config.Config
	// LoadConfig reads the config file again, as Config was read, for a
	// reload (`slop-bot config reload`); nil refuses reloads.
	LoadConfig func() (*config.Config, error)
	Paths      *paths.Paths
	Logger     *slog.Logger
	Clock      clock.Clock
	// Doctor runs doctor's checks as the daemon sees the machine, for
	// "Needs attention"; nil runs none.
	Doctor func(context.Context) *doctor.Report
	// CLIReference is the briefing's command list, generated from the CLI's
	// command tree (which imports this package, so it hands it in).
	CLIReference briefing.Commands
	// CLIPath is how agents run slop-bot; "" means this binary.
	CLIPath string
	// Harnesses replaces the registry's drivers for the configured
	// harnesses, by name: tests run fakes this way. A configured harness
	// it doesn't name isn't loaded.
	Harnesses map[string]*registry.Driver
	// Registry is the harnesses the config's names are looked up in; nil is
	// registry.Builtin. Tests give their own, so a harness they register
	// doesn't leak into Builtin, where a second registration panics.
	Registry *registry.Registry
	// GitHub runs gh for the tickets shared there; nil is the machine's own.
	// Tests give a fake.
	GitHub execx.Runner
	// TUIGrace is how long a hung-up attach's TUI gets to exit on SIGHUP
	// before it is killed; 0 is DefaultTUIGrace.
	TUIGrace time.Duration
	// TmuxSocket names the daemon's tmux server (tmux -L); "" is
	// sessionhost.DefaultSocket. Tests use one each.
	TmuxSocket string
	// LockWait is how long a start waits for another holder of the
	// instance lock to let go; 0 is DefaultLockWait.
	LockWait time.Duration
	// StopTimeout bounds the shutdown; 0 is StopTimeout. Tests shorten it to
	// see what a drain past its deadline does.
	StopTimeout time.Duration
	// StartTimeout bounds starting one agent (agents.Options.StartTimeout);
	// 0 is agents.DefaultStartTimeout. Tests on a sped-up clock lengthen it
	// to the wall's.
	StartTimeout time.Duration
}

// Daemon is the running slop-bot. Run builds it in two phases: it opens
// what it holds (the instance lock and the databases), then builds every
// component on them, with all their dependencies known, then starts them.
type Daemon struct {
	opts  *Options
	user  tickets.UserID
	ready chan struct{}
	// ghLogin is asked only when the ticketing system isn't GitHub's own,
	// which knows its login.
	ghLogin ghLogin

	// Set by open.
	web        *webapi.Server
	history    *conversation.Service
	cleanup    *retention.Service
	generation atomic.Pointer[string]
	chats      *orchestrator.Runtime
	locks      *lockSet
	state      *state.State
	artifacts  *artifact.Store
	copies     *fileinput.Copies
	backend    *backends.Backend
	names      *branchnames.Service
	tickets    tickets.TicketingSystem
	machine    ident.MachineID
	// live is the config in force: the file's, with the user's runtime
	// overrides from state.db, and the live keys of every reload since.
	live *liveconfig.Live

	// Set by build.
	startedAt      time.Time
	server         *control.Server
	attachmentsDir string
	webhooks       *githubhook.Queue
	agents         *agents.Manager
	reviews        *reviews.Service
	triggers       *triggers.Service
	sharing        *sharing.Service
	watcher        *githubwatch.Watcher
	checks         *doctor.Monitor
	guard          *toolGuard
	transcripts    *store.Library
	archive        *store.Archive
	harnesses      *Harnesses
	// A reload can create the shared tmux server for either driver,
	// and the hook hub when the first TUI harness is added.
	tmuxHost *sessionhost.Tmux
	tuiMu    sync.Mutex
	host     sessionhost.SessionHost
	hub      *hookHub
	tui      *tuidriver.Sessions
	// reloads serialises reloads of the config file.
	reloads sync.Mutex
	// leadSweeps serialises lead sweeps: two at once could let the older
	// snapshot's text overwrite the newer sweep's coalesced notice.
	leadSweeps sync.Mutex
	// leadSweeper runs them; nil with no team workflow.
	leadSweeper *lifecycle.Periodic
}

// New checks the daemon's options; nothing opens or starts until Run.
func New(opts *Options) (*Daemon, error) {
	if opts == nil || opts.Config == nil || opts.Paths == nil || opts.Logger == nil || opts.Clock == nil {
		return nil, errors.New("daemon: New needs Config, Paths, Logger and Clock")
	}
	user, err := userID(opts.Config)
	if err != nil {
		return nil, err
	}
	// No agent can start without the briefing, so a daemon that can't read
	// it says so now rather than at the first ticket.
	if err := opts.Config.CheckFiles(); err != nil {
		return nil, err
	}
	o := *opts
	if o.CLIPath == "" {
		if o.CLIPath, err = os.Executable(); err != nil {
			return nil, fmt.Errorf("daemon: finding its own binary: %w", err)
		}
	}
	return &Daemon{opts: &o, user: user, ready: make(chan struct{}),
		ghLogin: ghLogin{commands: execx.Exec{Timeout: reviews.DefaultTimeout}}}, nil
}

// Run opens and builds the daemon, starts every component, serves until
// ctx ends, then stops them and closes what it opened.
func (d *Daemon) Run(ctx context.Context) (err error) {
	for _, w := range d.opts.Paths.Warnings {
		d.opts.Logger.Warn("daemon: " + w)
	}
	if err := d.open(ctx); err != nil {
		return errors.Join(err, d.close())
	}
	defer func() { err = errors.Join(err, d.close()) }()
	group, err := d.build(ctx)
	if err != nil {
		return err
	}
	d.startedAt = d.opts.Clock.Now()
	if err := group.Start(ctx); err != nil {
		return err
	}
	if addr := d.WebAddr(); addr != "" {
		d.opts.Logger.Info("web API listening", "target", addr)
	}
	d.opts.Logger.Info("slop-bot daemon running", "socket", d.opts.Paths.Socket(), "version", version.String())
	close(d.ready)
	<-ctx.Done()
	d.opts.Logger.Info("slop-bot daemon stopping")
	timeout := d.opts.StopTimeout
	if timeout <= 0 {
		timeout = StopTimeout
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	return group.Stop(stopCtx)
}

// Ready is closed once every component has started and the socket serves.
func (d *Daemon) Ready() <-chan struct{} { return d.ready }

// WebAddr returns the bound listener after Ready, or empty when disabled.
func (d *Daemon) WebAddr() string { return d.web.Addr() }

// open takes the instance locks and opens the databases.
func (d *Daemon) open(ctx context.Context) error {
	o := d.opts
	var err error
	if d.locks, err = acquireLocks(ctx, &lockOptions{Paths: lockPaths(o.Paths), Wait: o.LockWait, Clock: o.Clock}); err != nil {
		return err
	}
	if err := d.checkLegacyWorkflowBeforeOpen(ctx); err != nil {
		return err
	}
	if d.state, err = state.Open(ctx, &state.Options{Path: o.Paths.StateDB(), Logger: o.Logger, Clock: o.Clock}); err != nil {
		return err
	}
	if err := d.compactLeadSweeps(ctx); err != nil {
		return err
	}
	d.artifacts, err = artifact.Open(ctx, &artifact.Options{Paths: o.Paths, Logger: o.Logger, Clock: o.Clock, Agents: d.state.Agents,
		MaxBytes: o.Config.Artifacts.MaxBytes, TotalBytes: o.Config.Artifacts.TotalBytes})
	if err != nil {
		return err
	}
	if d.machine, err = d.state.Settings.MachineID(ctx); err != nil {
		return err
	}
	if d.live, err = liveconfig.Load(ctx, &liveconfig.Options{
		Config: o.Config, Concurrency: d.state.Concurrency, Defaults: d.state.Settings, Switches: d.state.Settings, Events: d.state.Events,
		Loaded: d.loaded, Logger: o.Logger,
	}); err != nil {
		return err
	}
	if d.backend, err = backends.Open(ctx, &backends.Options{Config: o.Config, Live: d.live, Paths: o.Paths, Logger: o.Logger, Clock: o.Clock,
		User: d.user, Machine: d.machine, Writes: d.state.Writes,
		PendingWorkflow: func(ctx context.Context, id ident.TicketID) (bool, error) {
			rows, err := d.state.WorkflowJournal.ForTicket(ctx, id)
			return len(rows) > 0, err
		}}); err != nil {
		return err
	}
	d.tickets = d.backend.System
	if err := d.openHistory(ctx); err != nil {
		return err
	}
	if d.web, err = webapi.Listen(ctx, &o.Config.Web, d.tickets, o.Logger); err != nil {
		return fmt.Errorf("web.listen: %w", err)
	}
	d.web.Media.Store = d.artifacts
	d.generation.Store(new(uuid.NewString()))
	if err := d.openRetention(ctx); err != nil {
		return err
	}
	if err := d.useTicketStore(ctx); err != nil {
		return err
	}
	if d.backend.User != "" {
		d.user = d.backend.User
	}
	return nil
}

// legacyInspectPaths gives the ticketing paths used for the pre-migration
// old-workflow check. Local ticketing works on a temporary copy of
// tickets.db (and its WAL sidecars) so opening the backend for the check
// cannot migrate or otherwise touch the real file: a refused start leaves
// both state.db and tickets.db as the old binary left them. Other backends
// do not open tickets.db.
func legacyInspectPaths(o *Options) (*paths.Paths, func(), error) {
	if o.Config.Ticketing.System != config.TicketingLocal {
		return o.Paths, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "slop-bot-legacy-inspect-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := copyFileIfExists(o.Paths.TicketsDB()+suffix, filepath.Join(dir, "tickets.db"+suffix)); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	p := *o.Paths
	p.Data.Path = dir
	return &p, cleanup, nil
}

func copyFileIfExists(src, dst string) error {
	b, err := os.ReadFile(src) // #nosec G304 -- the daemon's own data file
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600) // #nosec G304,G703 -- inside the temporary inspect dir
}

// openHistory opens the Console's conversations: with the web on, or when
// there are some from when it was.
func (d *Daemon) openHistory(ctx context.Context) error {
	o := d.opts
	_, err := os.Stat(o.Paths.ConversationsDB())
	if !o.Config.Web.Enabled && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	d.history, err = conversation.Open(ctx, o.Paths, o.Clock, o.Logger)
	return err
}

// openRetention sets up the clean-up of conversations, and finishes one
// that was cut short.
func (d *Daemon) openRetention(ctx context.Context) error {
	if d.history == nil {
		return nil
	}
	o := d.opts
	d.cleanup = &retention.Service{Paths: o.Paths, Config: o.Config, Clock: o.Clock, Media: d.artifacts, Changed: func() {
		d.generation.Store(new(uuid.NewString()))
		d.history.Changes.Notify()
	}}
	if err := d.cleanup.Recover(ctx); err != nil {
		return err
	}
	d.web.Retention.Service = d.cleanup
	return nil
}

// useTicketStore has each database that refuses rows of retired tickets go by
// the ones of the ticket store now in use. It follows openRetention, which
// may have a purge of the store used before to finish.
func (d *Daemon) useTicketStore(ctx context.Context) error {
	dbs := []interface {
		UseTicketStore(ctx context.Context, store string) error
	}{d.state, d.artifacts}
	if d.history != nil {
		dbs = append(dbs, d.history)
	}
	for _, db := range dbs {
		if err := db.UseTicketStore(ctx, d.backend.Store); err != nil {
			return err
		}
	}
	return nil
}

// checkLegacyWorkflowBeforeOpen refuses an enabled workflow with live old
// workflow rows before either database is migrated, so a refusal leaves
// state.db and tickets.db as the previous binary left them. Rows whose
// tickets are finished or gone are ignored.
//
// compat-shim: remove after 2027-02-01, with Manager.checkLegacyWorkflow's
// row check and a migration dropping workflow_tickets (debt 144).
func (d *Daemon) checkLegacyWorkflowBeforeOpen(ctx context.Context) error {
	o := d.opts
	if !o.Config.WorkflowDefaultsOn() {
		return nil
	}
	ids, err := state.LegacyWorkflowTicketIDs(ctx, o.Paths.StateDB())
	if err != nil || len(ids) == 0 {
		return err
	}
	inspectPaths, cleanup, err := legacyInspectPaths(o)
	if err != nil {
		return fmt.Errorf("slop-bot: preparing to check the old workflow rows: %w", err)
	}
	defer cleanup()
	// Only Get runs on this temporary backend, before state opens; it is
	// closed before the daemon opens its own. Reads do not depend on the
	// backend's machine or the GitHub login User, and there are no writes.
	backend, err := backends.Open(ctx, &backends.Options{
		Config: o.Config, Paths: inspectPaths, Logger: o.Logger, Clock: o.Clock, User: d.user,
		PendingWorkflow: func(context.Context, ident.TicketID) (bool, error) { return false, nil },
	})
	if err != nil {
		return fmt.Errorf("slop-bot: opening ticketing to check the old workflow rows: %w", err)
	}
	active, checkErr := teamflow.ActiveLegacyRows(ctx, backend.System, ids)
	closeErr := backend.Close()
	if checkErr != nil {
		return fmt.Errorf("slop-bot: checking the old workflow rows against ticketing: %w", checkErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if len(active) > 0 {
		return state.LegacyWorkflowError(len(active), o.Paths.StateDB())
	}
	return nil
}

// close closes what open opened, in reverse.
func (d *Daemon) close() error {
	var errs []error
	if d.web != nil {
		errs = append(errs, d.web.Close())
	}
	if d.history != nil {
		errs = append(errs, d.history.Close())
	}
	if d.backend != nil {
		errs = append(errs, d.backend.Close())
	}
	if d.copies != nil {
		errs = append(errs, d.copies.Close())
	}
	if d.artifacts != nil {
		errs = append(errs, d.artifacts.Close())
	}
	if d.state != nil {
		errs = append(errs, d.state.Close())
	}
	if d.locks != nil {
		errs = append(errs, d.locks.release())
	}
	return errors.Join(errs...)
}

// build makes every component on what open opened, and returns them as the
// group Run starts, in order.
func (d *Daemon) build(ctx context.Context) (*lifecycle.Group, error) {
	o := d.opts
	git, err := gitx.New(&gitx.Options{Bin: "git", Logger: o.Logger})
	if err != nil {
		return nil, err
	}
	d.guard = &toolGuard{
		guard: mergeguard.New(&mergeguard.Options{
			RequiredAssignee: d.user, Machine: d.machine, Classifier: mergeguard.NewClassifier(git), Tickets: d.tickets, Grants: d.state.MergeGrants, Links: d.state.Reviews,
			Prover: guardProver{d}, Logger: o.Logger,
		}),
		events: d.state.Events, logger: o.Logger,
	}
	harnesses, err := d.buildHarnesses()
	if err != nil {
		return nil, err
	}
	d.live.SettleDefault()
	if d.archive, err = store.NewArchive(&store.ArchiveOptions{
		Dir: o.Paths.TranscriptsDir(), Index: d.state.Transcripts, Retain: o.Config.Retention.Transcripts.D(), Clock: o.Clock,
	}); err != nil {
		return nil, err
	}
	d.transcripts = store.NewLibrary(harnesses, d.archive)
	wts, err := d.buildWorktrees(git)
	if err != nil {
		return nil, err
	}
	live, err := d.state.Agents.ListLive(ctx)
	if err != nil {
		return nil, err
	}
	d.copies, err = fileinput.Recover(o.Paths, o.Logger, live)
	if err != nil {
		return nil, err
	}
	files := fileinput.Target{Store: d.artifacts, Copies: d.copies}
	githubRunner := o.GitHub
	if githubRunner == nil {
		githubRunner = execx.Exec{Timeout: githubTimeout}
	}
	projects := &githubapi.Projects{Git: git, Forges: forges.New(githubRunner)}
	if d.agents, err = agents.New(&agents.Options{
		Files:  files,
		Config: d.live, Concurrency: d.live, Paths: o.Paths, State: d.state, Tickets: d.tickets,
		RequireAssignment: d.backend.User != "", CursorKey: d.backend.CursorKey, Machine: d.machine, Harnesses: harnesses, Worktrees: wts, User: d.user, Logger: o.Logger,
		Clock: o.Clock, CLI: o.CLIPath, CLIReference: o.CLIReference, Transcripts: d.transcripts,
		Credentials: control.AgentTokens{}, Reviews: d.reviews, Projects: projects, StartTimeout: o.StartTimeout,
	}); err != nil {
		return nil, err
	}
	if d.cleanup != nil {
		d.cleanup.ActiveTickets = d.agents.RetentionHolds
	}
	d.triggers = triggers.New(&triggers.Options{Config: d.live, History: triggers.GitHistory{Git: git}, State: d.state, Tickets: d.tickets, User: d.user, Clock: o.Clock})
	d.buildSharing(githubRunner, projects)
	checks := d.machineChecks()
	d.wireWeb(o)
	chats := d.buildChats(&files, wts, git)
	return lifecycle.NewGroup(o.Logger,
		&lifecycle.Func{
			N:         "ticket feed",
			StartFunc: d.startFeed,
			StopFunc:  func(ctx context.Context) error { return d.tickets.Stop(ctx) },
		},
		d.retentionSweep(),
		// The socket outlives the agents: they call done and ask while
		// they drain, and resumed agents call it as they start.
		&lifecycle.Func{
			N: "control socket",
			StartFunc: func(context.Context) error {
				listener, err := control.Listen(o.Paths.Socket(), o.Logger)
				if err != nil {
					return err
				}
				d.server.Start(listener, tokenResolver{d.state.Agents})
				return nil
			},
			// Stopping the server closes the listener, which removes the
			// socket file.
			StopFunc: func(ctx context.Context) error { return d.server.Stop(ctx) },
		},
		// Stopped after the agents, which let go of their sessions first;
		// started after them, once they have taken their sessions back.
		d.tuiSessions(),
		// Stopped after the agents, whose verbs start its lookups.
		&lifecycle.Func{N: "reviews", StopFunc: func(context.Context) error { d.reviews.Close(); return nil }},
		&agentsComponent{manager: d.agents},
		d.orphanedSessions(),
		&lifecycle.Periodic{N: "repo triggers", Every: time.Hour, Clock: o.Clock, Logger: o.Logger, Run: d.triggers.Sweep},
		&lifecycle.Periodic{N: "review links", Every: time.Hour, Clock: o.Clock, Logger: o.Logger, Run: d.recheckReviewLinks},
		// Stopped before the agents, which it tells of an issue it made.
		&lifecycle.Periodic{N: "shared tickets", Every: sharing.SyncEvery, Clock: o.Clock, Logger: o.Logger, Run: d.sharing.Sync},
		&lifecycle.Periodic{N: "github watch", Every: d.watcher.Tick(), Clock: o.Clock, Logger: o.Logger, Run: d.watcher.Poll, Wake: d.watcher.Wake()},
		checks,
		chats, d.webhookQueue(), d.web,
		d.workflowPoll(),
		d.leadSweep(),
	).BoundExits(shutdown.ExitWait, o.Clock), nil
}

// buildWorktrees wires the branch names, review links and worktrees, which
// share one record of each ticket's branches.
func (d *Daemon) buildWorktrees(git *gitx.Git) (*worktree.Manager, error) {
	o := d.opts
	stores, _ := d.backend.System.(tickets.Stores)
	d.names = branchnames.New(&branchnames.Options{Store: d.state.TicketBranches, Stores: stores, Logger: o.Logger})
	d.reviews = reviews.New(&reviews.Options{
		Store: d.state.Reviews, Agents: d.state.Agents, Names: d.names, Workflow: d.tickets, Repos: d.live, Git: git,
		Forges: forges.New(execx.Exec{Timeout: reviews.DefaultTimeout}), Logger: o.Logger, Clock: o.Clock,
	})
	return worktree.NewManager(&worktree.Options{WorkspaceDir: o.Config.WorkspaceDir, Repos: d.live, Git: git, Reviews: d.reviews, Names: d.names, Logger: o.Logger})
}

func (d *Daemon) buildChats(files *fileinput.Target, wts *worktree.Manager, git *gitx.Git) lifecycle.Component {
	if !d.opts.Config.Web.Enabled {
		return &lifecycle.Func{N: "orchestrators"}
	}
	d.chats = orchestrator.New(&orchestrator.Options{
		Files: *files, History: d.history, Current: d.live.Current, Driver: d.chatDriver, Ticket: d.tickets.Get,
		Worktrees: wts, Git: git, CLI: d.opts.CLIPath,
	})
	d.web.Chat = chat.Service{Runtime: d.chats, History: d.history, Current: d.live.Current, Driver: d.chatDriver}
	return d.chats
}

// githubTimeout bounds one call to GitHub.
const githubTimeout = 10 * time.Second

func (d *Daemon) buildSharing(runner execx.Runner, projects *githubapi.Projects) {
	// Without one there is no home for a text to name.
	home, _ := os.UserHomeDir()
	client := &githubapi.Client{Runner: runner}
	d.watcher = githubwatch.New(&githubwatch.Options{
		Config: d.live, Store: d.state.GitHubWatches, Shares: d.state.IssueShares, GitHub: client, Projects: projects,
		Webhook:  d.opts.Config.Web.TakesWebhooks(),
		TellUser: d.agents.TellUser, Told: d.agents.UserTold, Logger: d.opts.Logger, Clock: d.opts.Clock,
	})
	d.sharing = sharing.New(&sharing.Options{
		Tickets: d.tickets, Store: d.state.IssueShares, Config: d.live, GitHub: client,
		Projects: projects, Teller: d.agents, Machine: d.machine,
		Home: home, Logger: d.opts.Logger, Clock: d.opts.Clock,
	})
}

func (d *Daemon) wireWeb(o *Options) {
	d.attachmentsDir = filepath.Join(o.Paths.Data.Path, "attachments")
	d.server = control.NewServer(&control.ServerOptions{Logger: o.Logger, Errors: ErrorCodes(), Version: version.String()})
	d.routes()
	d.web.Legacy = d.legacyWebHandler()
	d.web.Guard = (&webGuard{token: o.Config.Web.Token}).serve
	d.wireWebhook()
	if o.Config.Web.ServesKanban() {
		d.web.ControlAPI = newKanbanAPI(d.server)
		d.web.Pages = append(d.web.Pages, webapi.Page{
			ID: "kanban", Name: "Kanban", Summary: "See every ticket and where it's up to",
			Path: "/kanban/", Available: newKanbanUI(&o.Config.Web).built,
		})
	}
}

// agentsComponent runs the agent manager. It is a lifecycle.Exiter: a Stop
// that gives up at its deadline leaves agents' work still stopping, and the
// group waits for it (bounded, shutdown.ExitWait) before Run closes the
// stores it writes to.
type agentsComponent struct{ manager *agents.Manager }

func (c *agentsComponent) Name() string                    { return "agents" }
func (c *agentsComponent) Start(ctx context.Context) error { return c.manager.Start(ctx) }
func (c *agentsComponent) Stop(ctx context.Context) error  { return c.manager.Stop(ctx) }

// Exited implements lifecycle.Exiter.
func (c *agentsComponent) Exited() <-chan struct{} { return c.manager.Exited() }

// The group must be able to wait for it.
var _ lifecycle.Exiter = (*agentsComponent)(nil)

// routes registers every route group on the server, each with only what it
// uses.
func (d *Daemon) routes() {
	o := d.opts
	auto := &autonomy{settings: d.state.Settings, cfg: o.Config}
	svc := ticketsvc.New(&ticketsvc.Options{
		Tickets: d.tickets, Config: d.live, User: d.user, Machine: d.machine, Loaded: d.loaded,
		Live: liveAgents{d.state.Agents}, Autonomy: auto, Teller: d.agents,
		Workflow: d.agents.Flow(), LetGo: d.agents.LetGo,
	})
	var githubProjects map[string]string
	if o.Config.Ticketing.System == "github" {
		githubProjects = map[string]string{}
		for _, r := range o.Config.Repos {
			githubProjects[r.Name] = r.Project
		}
	}
	workflowOn := func() bool { return d.live.Current().WorkflowDefaultsOn() }
	views := &views{svc: svc, reviews: d.state.Reviews, workflow: d.agents.Flow(), githubProjects: githubProjects, machine: d.machine}
	debts := debt.New(&debt.Options{Store: d.state.Debts, Tickets: ticketStatus{d.tickets}, Config: d.live})
	tr := &ticketRoutes{svc: svc, views: views, reviews: d.reviews, mover: d.agents, history: d.state.Agents,
		debt: debts, audits: d.triggers, workflowSessions: d.state.WorkflowSessions,
		cfg: d.live, notify: d.agents, decider: d.agents, images: d.artifacts, sharing: d.sharing, logger: o.Logger}
	tr.register(d.server)
	(&artifactRoutes{store: d.artifacts}).register(d.server)
	(&debtRoutes{log: debts}).register(d.server)
	(&attachmentRoutes{store: d.artifacts, tickets: svc}).register(d.server)
	ar := &agentRoutes{
		agents: d.agents, history: d.state.Agents, inbox: d.state.Messages, asks: d.state.Messages, tickets: svc, views: views,
		events: d.state.Events, autonomy: auto, guard: d.guard,
		status: &statusReader{user: d.user, agents: d.state.Agents, live: d.agents, tickets: svc, activity: d.state.Events, reviews: d.state.Reviews,
			feed: d.tickets, now: o.Clock.Now,
			debt: debts, autonomy: auto, cfg: o.Config, settings: d.live, workflow: workflowOn, triggers: d.triggers,
			attention: d.attention(svc)},
	}
	ar.register(d.server)
	d.web.Actions.Manager = d.agents
	d.web.Management = management.Service{
		Tickets: svc, Agents: d.agents, Live: d.live, Loaded: d.harnesses.Loaded, Sharing: d.sharing,
		Receipts: d.state.Receipts, Backend: d.backend.CursorKey,
	}
	d.web.Reads = reads.Service{
		Generation: func() string { return *d.generation.Load() },
		// The web page is the user's.
		Status: func(ctx context.Context) (*api.Status, error) { return ar.status.read(ctx, ident.UserPrincipal()) },
		Detail: tr.detail, Tickets: d.tickets, Completions: d.backend.Completions,
		Summaries: func(ctx context.Context, ts []*tickets.Ticket) []api.Ticket {
			out := views.tickets(ts)
			views.withReviews(ctx, *out)
			return *out
		},
		Debt: func(ctx context.Context) ([]api.Debt, error) {
			ds, err := debts.List(ctx, &state.DebtQuery{})
			return apiDebts(ds), err
		},
		Current: d.live.Current, Loaded: d.harnesses.Loaded, Now: o.Clock.Now,
		Events: d.state.Events, Messages: d.state.Messages, Agents: d.state.Agents, Grants: d.state.MergeGrants, Transcripts: d.transcripts,
	}
	(&hostRoutes{host: d.agents}).register(d.server)
	(&concurrencyRoutes{limits: d.live, scheduler: d.agents}).register(d.server)
	(&harnessRoutes{live: d.live, harnesses: d.harnesses, agents: d.state.Agents, limits: d.agents, scheduler: d.agents,
		preview: d.previewReload}).register(d.server)
	(&configRoutes{reload: d.reload}).register(d.server)
	d.web.Terminals.Agents = d.agents
	d.web.Terminals.Lease = o.Config.Agents.AttachLease.D()
	d.web.Terminals.Clock = o.Clock
	(&attachRoutes{
		web:    &d.web.Terminals,
		agents: d.agents, clock: o.Clock, lease: o.Config.Agents.AttachLease.D(), tuiGrace: o.TUIGrace,
		stopping: d.server.Stopping(), logger: o.Logger,
	}).register(d.server)
	(&observeRoutes{elsewhere: d.agents.Elsewhere, agents: d.state.Agents, events: d.state.Events, transcripts: d.transcripts, clock: o.Clock}).register(d.server)
	(&hookRoutes{hub: func() *hookHub { _, hub := d.tuiHost(); return hub }}).register(d.server)
	(&worktreeRoutes{worktrees: d.agents}).register(d.server)
	(&healthRoutes{webAddr: d.web.AppAddr(), webOrigin: o.Config.Web.ExternalOrigin, configFile: o.ConfigFile,
		startedAt: func() time.Time { return d.startedAt }, socket: o.Paths.Socket(), feed: d.tickets, host: d.agents, machine: d.machine}).register(d.server)
}

// SweepEvery is how often the retention sweep runs: retention is counted
// in days, so an hour late is nothing.
const SweepEvery = time.Hour

// The feed, messages, history, agents and archives can all carry
// ticket links. Only unlinked events may expire independently.
func (d *Daemon) retentionSweep() lifecycle.Component {
	return &lifecycle.Periodic{
		N: "retention sweep", Every: SweepEvery, Clock: d.opts.Clock, Logger: d.opts.Logger,
		Run: func(ctx context.Context) error { return d.sweep(ctx) },
	}
}

func (d *Daemon) sweep(ctx context.Context) error {
	now, r := d.opts.Clock.Now(), &d.opts.Config.Retention
	// Check notices dedupe only matters for recent runs, so they share
	// the events retention: a claim older than it can never suppress a
	// live re-notification.
	eventsCutoff := cutoff(now, r.Events)
	_, err := d.state.Pruner.Prune(ctx, &state.PruneCutoffs{
		Events:       eventsCutoff,
		CheckNotices: eventsCutoff,
	})
	if err == nil && d.cleanup != nil {
		return d.cleanup.Sweep(ctx)
	}
	return err
}

// cutoff is what a retention prunes before: the zero time, which prunes
// nothing, for a retention of 0 (kept for good).
func cutoff(now time.Time, keep config.Duration) time.Time {
	if keep == 0 {
		return time.Time{}
	}
	return now.Add(-keep.D())
}

// startFeed resumes the ticket feed from the cursor the scheduler saved. A
// cursor the system no longer knows (a restored backup) replays from the
// start, which at-least-once consumers handle.
func (d *Daemon) startFeed(ctx context.Context) error {
	cursor, _, err := d.state.Cursors.Get(ctx, d.backend.CursorKey)
	if err != nil {
		return err
	}
	err = d.tickets.Start(ctx, tickets.Cursor(cursor))
	if errors.Is(err, tickets.ErrInvalidCursor) {
		d.opts.Logger.Warn("daemon: the ticket feed's cursor is unknown; replaying from the start", "cursor", cursor)
		return d.tickets.Start(ctx, "")
	}
	return err
}

// loaded reports whether the daemon runs a harness. Before the harnesses
// are built (Load reads the overrides first) every one counts.
func (d *Daemon) loaded(name string) bool {
	return d.harnesses == nil || d.harnesses.Loaded(name)
}

// userID is who this slop-bot runs for.
func userID(cfg *config.Config) (tickets.UserID, error) {
	name, err := cfg.UserName()
	return tickets.UserID(name), err
}
