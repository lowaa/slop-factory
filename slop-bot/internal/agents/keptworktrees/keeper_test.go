package keptworktrees_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/agents/keptworktrees"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// agents returns the records a test gives it and records what it is told.
type agents struct {
	mu        sync.Mutex
	all       []*state.Agent
	allErr    error
	live      map[ident.TicketID]*state.Agent
	liveErr   error
	released  map[ident.TicketID]bool
	relErr    error
	removeErr error
	removed   []string
}

func (a *agents) WithWorktrees(context.Context) ([]*state.Agent, error) { return a.all, a.allErr }

func (a *agents) LiveForTicket(_ context.Context, t ident.TicketID) (*state.Agent, error) {
	if a.liveErr != nil {
		return nil, a.liveErr
	}
	if l, ok := a.live[t]; ok {
		return l, nil
	}
	return nil, state.ErrNotFound
}

func (a *agents) ReleasedForTicket(_ context.Context, t ident.TicketID) (bool, error) {
	return a.released[t], a.relErr
}

func (a *agents) RemoveWorktree(_ context.Context, id ident.AgentID, repo string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.removed = append(a.removed, string(id)+"/"+repo)
	return a.removeErr
}

type ticketStore map[ident.TicketID]*tickets.Ticket

// errTicket is a ticket whose read fails.
const errTicket ident.TicketID = "unreadable"

func (s ticketStore) Get(_ context.Context, id ident.TicketID) (*tickets.Ticket, error) {
	if id == errTicket {
		return nil, errors.New("ticketing down")
	}
	if t, ok := s[id]; ok {
		return t, nil
	}
	return nil, tickets.ErrNotFound
}

// worktrees answers by path what a test gives it, and records what it is
// asked to remove.
type worktrees struct {
	mu       sync.Mutex
	findings map[string]*worktree.Findings
	checkErr map[string]error
	keep     map[string][]worktree.Reason
	forceErr error
	scan     []*worktree.Worktree
	scanErr  error
	cleaned  []string
	forced   []string
	ctxs     []context.Context
}

func (w *worktrees) Check(_ context.Context, _ ident.TicketID, wt *worktree.Worktree) (*worktree.Findings, error) {
	if err := w.checkErr[wt.Path]; err != nil {
		return nil, err
	}
	if f := w.findings[wt.Path]; f != nil {
		return f, nil
	}
	return &worktree.Findings{}, nil
}

func (w *worktrees) Cleanup(ctx context.Context, _ ident.TicketID, wts []*worktree.Worktree) []*worktree.CleanupResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ctxs = append(w.ctxs, ctx)
	out := make([]*worktree.CleanupResult, 0, len(wts))
	for _, wt := range wts {
		w.cleaned = append(w.cleaned, wt.Path)
		reasons := w.keep[wt.Path]
		out = append(out, &worktree.CleanupResult{Worktree: wt, Removed: len(reasons) == 0, Reasons: reasons})
	}
	return out
}

func (w *worktrees) ForceCleanup(ctx context.Context, _ ident.TicketID, wt *worktree.Worktree) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ctxs = append(w.ctxs, ctx)
	w.forced = append(w.forced, wt.Path)
	return w.forceErr
}

func (w *worktrees) Scan(context.Context) ([]*worktree.Worktree, error) { return w.scan, w.scanErr }

// starts hands out the start place, or refuses it, as a test says.
type starts struct {
	err     error
	ctx     context.Context
	claimed []ident.TicketID
	done    int
}

func (s *starts) Claim(ctx context.Context, t ident.TicketID) (context.Context, func(), error) {
	s.claimed = append(s.claimed, t)
	if s.err != nil {
		return nil, nil, s.err
	}
	if s.ctx != nil {
		ctx = s.ctx
	}
	return ctx, func() { s.done++ }, nil
}

type report struct {
	ticket  ident.TicketID
	results []*worktree.CleanupResult
}

type keeper struct {
	*keptworktrees.Keeper
	agents    *agents
	tickets   ticketStore
	worktrees *worktrees
	starts    *starts
	cfg       *config.Config
	reports   []report
	log       *bytes.Buffer
}

func newKeeper(t *testing.T) *keeper {
	t.Helper()
	k := &keeper{
		agents:  &agents{live: map[ident.TicketID]*state.Agent{}, released: map[ident.TicketID]bool{}},
		tickets: ticketStore{}, starts: &starts{},
		worktrees: &worktrees{findings: map[string]*worktree.Findings{}, checkErr: map[string]error{}, keep: map[string][]worktree.Reason{}},
		cfg:       &config.Config{WorkspaceDir: t.TempDir(), Repos: []config.Repo{{Name: "app", Path: "/repos/app"}, {Name: "lib", Path: "/repos/lib"}}},
		log:       &bytes.Buffer{},
	}
	k.Keeper = keptworktrees.New(&keptworktrees.Deps{
		Agents: k.agents, Tickets: k.tickets, Worktrees: k.worktrees, Starts: k.starts,
		Layout: layout, Config: func() *config.Config { return k.cfg },
		Report: func(_ context.Context, t ident.TicketID, r []*worktree.CleanupResult) {
			k.reports = append(k.reports, report{t, r})
		},
		Logger: slog.New(slog.NewTextHandler(k.log, nil)),
	})
	return k
}

// layout is the worktrees a record names, as the Manager lays them out.
func layout(a *state.Agent) []*worktree.Worktree {
	out := make([]*worktree.Worktree, 0, len(a.Worktrees))
	for _, w := range a.Worktrees {
		out = append(out, &worktree.Worktree{Ticket: a.Ticket, Repo: w.Repo, Path: w.Path})
	}
	return out
}

var ended = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// record adds an agent of ticket recording a worktree of repo at path;
// ended unless live.
func (k *keeper) record(id ident.AgentID, ticket ident.TicketID, st state.AgentState, live bool, repo, path string) *state.Agent {
	a := &state.Agent{ID: id, Ticket: ticket, State: st, Worktrees: []state.Worktree{{Repo: repo, Path: path}}}
	if live {
		k.agents.live[ticket] = a
	} else {
		a.EndedAt = &ended
	}
	k.agents.all = append(k.agents.all, a)
	return a
}

func TestEachWorktreeIsListedWithWhereItStands(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateWorking, true, "app", "/ws/live")
	k.record("a2", "2", state.StateDone, false, "app", "/ws/kept")
	k.record("a3", "3", state.StateDone, false, "app", "/ws/removable")
	k.record("a4", "4", state.StateReleased, false, "app", "/ws/released")
	k.record("a5", "5", state.StateReleased, false, "app", "/ws/released-ended")
	k.record("a6", "6", state.StateDone, false, "app", "/ws/unchecked")
	unpushed := []worktree.Reason{{Kind: "unpushed", Detail: "2 commits"}}
	landed := []worktree.Landing{{}}
	k.worktrees.findings["/ws/kept"] = &worktree.Findings{Reasons: unpushed}
	k.worktrees.findings["/ws/removable"] = &worktree.Findings{Landed: landed}
	k.worktrees.findings["/ws/released-ended"] = &worktree.Findings{Reasons: unpushed}
	k.worktrees.checkErr["/ws/unchecked"] = errors.New("forge down")
	k.agents.released["4"] = true

	list, err := k.List(t.Context())
	require.NoError(t, err)
	got := map[string]keptworktrees.Status{}
	var order []string
	for _, e := range list {
		got[e.Worktree.Path] = e.Status
		order = append(order, e.Worktree.Path)
	}
	assert.Equal(t, map[string]keptworktrees.Status{
		"/ws/live": keptworktrees.InUse, "/ws/kept": keptworktrees.Kept, "/ws/removable": keptworktrees.Removable,
		"/ws/released": keptworktrees.Released, "/ws/released-ended": keptworktrees.Kept, "/ws/unchecked": keptworktrees.Unchecked,
	}, got, "a released worktree whose release has ended is checked like any other")
	assert.Equal(t, []string{"/ws/live", "/ws/kept", "/ws/removable", "/ws/released", "/ws/released-ended", "/ws/unchecked"}, order, "oldest agent first")
	assert.Equal(t, unpushed, list[1].Reasons)
	assert.Equal(t, landed, list[2].Landed)
	assert.Empty(t, list[2].Reasons)
	assert.EqualError(t, list[5].Err, "forge down")
}

func TestAReleaseThatCannotBeReadLeavesTheWorktreeUnchecked(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateReleased, false, "app", "/ws/t1-app")
	k.agents.relErr = errors.New("locked")
	list, err := k.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, keptworktrees.Unchecked, list[0].Status)
	assert.ErrorIs(t, list[0].Err, k.agents.relErr)
}

func TestAListThatCannotReadTheRecordsSaysSo(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.agents.allErr = errors.New("locked")
	_, err := k.List(t.Context())
	require.ErrorIs(t, err, k.agents.allErr)
}

func TestACleanIsRefusedWhileTheAgentIsLiveOrStarting(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		k := newKeeper(t)
		k.record("a1", "1", state.StateWorking, true, "app", "/ws/t1-app")
		_, err := k.Clean(t.Context(), "1", force)
		require.ErrorIs(t, err, keptworktrees.ErrInUse)
		assert.Contains(t, err.Error(), "a1")
		assert.Equal(t, 1, k.starts.done, "the start place is given back")

		k.starts.err = errors.New("ticket 1 is starting")
		_, err = k.Clean(t.Context(), "1", force)
		require.ErrorIs(t, err, keptworktrees.ErrInUse)
		require.ErrorIs(t, err, k.starts.err)
		assert.Empty(t, k.worktrees.cleaned)
		assert.Empty(t, k.worktrees.forced)
		assert.Empty(t, k.agents.removed)
	}
}

func TestACleanThatCannotTellWhetherTheAgentIsLiveRemovesNothing(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.agents.liveErr = errors.New("locked")
	_, err := k.Clean(t.Context(), "1", false)
	require.ErrorIs(t, err, k.agents.liveErr)
	assert.Empty(t, k.worktrees.cleaned)
}

// A clean runs to the end once it starts: cut short, it would leave a
// worktree removed but still recorded.
func TestACleanRunsDetachedFromItsCaller(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	claimed, cancel := context.WithCancel(t.Context())
	cancel()
	k.starts.ctx = claimed
	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Len(t, k.worktrees.ctxs, 1)
	assert.NoError(t, k.worktrees.ctxs[0].Err())
}

func TestAPlainCleanKeepsWhatHoldsWorkAndForgetsWhatItRemoves(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.record("a2", "1", state.StateDone, false, "lib", "/ws/t1-lib")
	k.worktrees.keep["/ws/t1-lib"] = []worktree.Reason{{Kind: "unpushed"}}
	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	require.Len(t, res, 2)
	assert.True(t, res[0].Removed)
	assert.False(t, res[1].Removed)
	assert.Equal(t, []string{"/ws/t1-app", "/ws/t1-lib"}, k.worktrees.cleaned)
	assert.Equal(t, []string{"a1/app"}, k.agents.removed)
}

func TestAPlainCleanLeavesAReleasedWorktreeAlone(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateReleased, false, "app", "/ws/t1-app")
	k.agents.released["1"] = true
	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.False(t, res[0].Removed)
	require.Len(t, res[0].Reasons, 1)
	assert.Equal(t, keptworktrees.ReleasedReason, res[0].Reasons[0].Kind)
	assert.Empty(t, k.worktrees.cleaned)

	k.agents.relErr = errors.New("locked")
	res, err = k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	assert.ErrorIs(t, res[0].Err, k.agents.relErr, "a release that can't be read isn't assumed over")
	assert.Empty(t, k.worktrees.cleaned)

	k.agents.released["1"] = false
	k.agents.relErr = nil
	res, err = k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	assert.True(t, res[0].Removed, "a release that has ended is cleaned like any other")
}

func TestAForcedCleanDiscardsEachWorktree(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateReleased, false, "app", "/ws/t1-app")
	k.record("a2", "1", state.StateDone, false, "lib", "/ws/t1-lib")
	k.agents.released["1"] = true
	res, err := k.Clean(t.Context(), "1", true)
	require.NoError(t, err)
	require.Len(t, res, 2)
	assert.True(t, res[0].Removed)
	assert.True(t, res[1].Removed)
	assert.Equal(t, []string{"/ws/t1-app", "/ws/t1-lib"}, k.worktrees.forced)
	assert.Empty(t, k.worktrees.cleaned)
	assert.Equal(t, []string{"a1/app", "a2/lib"}, k.agents.removed)
}

func TestAForcedCleanThatFailsForgetsNothing(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.worktrees.forceErr = errors.New("busy")
	res, err := k.Clean(t.Context(), "1", true)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.False(t, res[0].Removed)
	assert.ErrorIs(t, res[0].Err, k.worktrees.forceErr)
	assert.Empty(t, k.agents.removed)
}

// A worktree an ended agent kept, then the ticket's next agent reused, is
// one worktree: listed once under the newer agent, and forgotten by both.
func TestOnePathRecordedByTwoAgentsIsOneWorktree(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.record("a2", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.record("b1", "2", state.StateDone, false, "app", "/ws/t2-app")
	list, err := k.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, ident.AgentID("a2"), list[0].Agent.ID)

	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	require.Len(t, res, 1, "only ticket 1's")
	assert.Equal(t, []string{"/ws/t1-app"}, k.worktrees.cleaned)
	assert.Equal(t, []string{"a1/app", "a2/app"}, k.agents.removed)
}

func TestAWorktreeThatCannotBeForgottenIsLogged(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	k.agents.removeErr = errors.New("locked")
	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	assert.True(t, res[0].Removed)
	assert.Contains(t, k.log.String(), "forgetting a cleaned worktree")
}

// A first start that failed before its agent was recorded leaves a
// worktree only the disk knows of: a clean finds it from the ticket's
// configured repos.
func TestACleanFindsAWorktreeOnlyTheDiskKnows(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.tickets["1"] = &tickets.Ticket{ID: "1", Repos: []string{"app", "lib", "not configured", "missing"}}
	k.cfg.Repos = append(k.cfg.Repos, config.Repo{Name: "missing", Path: "/repos/missing"})
	for _, repo := range []string{"app", "lib", "not configured"} {
		require.NoError(t, os.Mkdir(filepath.Join(k.cfg.WorkspaceDir, worktree.DirName("1", repo)), 0o700))
	}
	k.record("a1", "1", state.StateDone, false, "app", "/ws/t1-app")
	res, err := k.Clean(t.Context(), "1", false)
	require.NoError(t, err)
	libPath := filepath.Join(k.cfg.WorkspaceDir, worktree.DirName("1", "lib"))
	assert.Equal(t, []string{"/ws/t1-app", libPath}, k.worktrees.cleaned, "the recorded app's, and lib's from disk")
	require.Len(t, res, 2)
	assert.Equal(t, &worktree.Worktree{Ticket: "1", Repo: "lib", Path: libPath, RepoPath: "/repos/lib"}, res[1].Worktree)
	assert.Equal(t, []string{"a1/app"}, k.agents.removed, "nothing records lib's")
}

func TestACleanOfATicketWithNoWorktreesSaysSo(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.tickets["1"] = &tickets.Ticket{ID: "1", Repos: []string{"app"}}
	_, err := k.Clean(t.Context(), "1", false)
	require.ErrorIs(t, err, keptworktrees.ErrNoWorktrees)
	_, err = k.Clean(t.Context(), "9", false)
	require.ErrorIs(t, err, keptworktrees.ErrNoWorktrees, "a ticket that is gone has only what is recorded")
}

func TestAtStartOnlyTheWorktreesNothingRecordsAreSwept(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", "9", state.StateDone, false, "app", "/ws/t9-app")
	k.worktrees.scan = []*worktree.Worktree{
		{Ticket: "9", Repo: "app", Path: "/ws/t9-app"},
		{Ticket: "10", Repo: "app", Path: "/ws/t10-app"},
	}
	k.worktrees.keep["/ws/t10-app"] = []worktree.Reason{{Kind: "unpushed"}}
	k.SweepUnrecorded(t.Context())
	assert.Equal(t, []string{"/ws/t10-app"}, k.worktrees.cleaned)
	require.Len(t, k.reports, 1, "what a sweep keeps is told, as at any cleanup")
	assert.Equal(t, ident.TicketID("10"), k.reports[0].ticket)
	assert.False(t, k.reports[0].results[0].Removed)
	assert.Empty(t, k.agents.removed, "nothing records it to forget")
}

func TestASweepThatCannotLookRemovesNothing(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*keeper){
		"the disk":    func(k *keeper) { k.worktrees.scanErr = errors.New("unreadable") },
		"the records": func(k *keeper) { k.agents.allErr = errors.New("locked") },
	} {
		k := newKeeper(t)
		k.worktrees.scan = []*worktree.Worktree{{Ticket: "10", Repo: "app", Path: "/ws/t10-app"}}
		fail(k)
		k.SweepUnrecorded(t.Context())
		assert.Empty(t, k.worktrees.cleaned, name)
		assert.Contains(t, k.log.String(), "level=WARN", name)
	}
}

func TestACleanThatCannotReadWhatToCleanRemovesNothing(t *testing.T) {
	t.Parallel()
	k := newKeeper(t)
	k.record("a1", errTicket, state.StateDone, false, "app", "/ws/t-app")
	_, err := k.Clean(t.Context(), errTicket, false)
	require.ErrorContains(t, err, "ticketing down")
	k.agents.allErr = errors.New("locked")
	_, err = k.Clean(t.Context(), errTicket, false)
	require.ErrorIs(t, err, k.agents.allErr)
	assert.Empty(t, k.worktrees.cleaned)
}
