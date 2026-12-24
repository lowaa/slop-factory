package branchnames_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clock "github.com/lowaa/go-server-kit/clock"
	"github.com/lowaa/slop-factory/slop-bot/internal/branchnames"
	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/reviews"
	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	"github.com/lowaa/slop-factory/slop-bot/internal/worktree"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// fixedStore is a ticket system whose every ticket is in one store.
type fixedStore ident.StoreID

func (s fixedStore) StoreOf(context.Context, ident.TicketID) (ident.StoreID, error) {
	return ident.StoreID(s), nil
}

// fakeForge is the forge both hosts' repo is on: it answers with the
// reviews the test opens, by branch and by URL, and records every branch
// it is asked about.
type fakeForge struct {
	mu    sync.Mutex
	byURL map[string]*forge.Review
	asked []string
}

func (f *fakeForge) Name() string                                { return "fake" }
func (f *fakeForge) Detect(*forge.Remote) (*forge.Project, bool) { return nil, false }

func (f *fakeForge) FindReview(_ context.Context, _ *forge.Project, branch string) (*forge.Review, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, branch)
	if branch == "" {
		return nil, errors.New("asked about no branch: every review in the repo would match")
	}
	for _, r := range f.byURL {
		if r.Branch == branch {
			c := *r
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeForge) Review(_ context.Context, _ *forge.Project, url string) (*forge.Review, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.byURL[url]
	if !ok {
		return nil, forge.ErrNotFound
	}
	c := *r
	return &c, nil
}

func (*fakeForge) Checks(context.Context, *forge.Project, *forge.Review) ([]forge.CheckRun, error) {
	return nil, nil
}

func (*fakeForge) ReviewURL(p *forge.Project, n int) string {
	return "https://" + p.Host + "/" + p.Path + "/pull/" + strconv.Itoa(n)
}

func (*fakeForge) RequiredChecks(context.Context, *forge.Project, string) ([]string, bool, error) {
	return nil, false, nil
}

// open opens a review of branch at head.
func (f *fakeForge) open(url, branch, head string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byURL[url] = &forge.Review{URL: url, Number: len(f.byURL) + 1, State: forge.StateOpen, Branch: branch, Head: head}
}

func (f *fakeForge) merge(url string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byURL[url].State = forge.StateMerged
}

func (f *fakeForge) askedAbout() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slicesClone(f.asked)
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

type oneForge struct{ f *fakeForge }

func (o oneForge) Resolve(string, *forge.Setting) (forge.Forge, *forge.Project, error) {
	return o.f, &forge.Project{Host: "forge.example", Path: "o/app"}, nil
}

type lookup map[string]*config.Repo

func (l lookup) Repo(name string) (*config.Repo, bool) { r, ok := l[name]; return r, ok }

// world is one remote and its forge, which hosts clone and share.
type world struct {
	t     *testing.T
	git   *gitx.Git
	root  string
	bare  string
	forge *fakeForge
}

func newWorld(t *testing.T) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	w := &world{t: t, git: gitxtest.New(t), root: root, bare: filepath.Join(root, "app.git"), forge: &fakeForge{byURL: map[string]*forge.Review{}}}
	w.run(root, "init", "-q", "--bare", "-b", "main", w.bare)
	seed := filepath.Join(root, "seed")
	w.run(root, "clone", "-q", w.bare, seed)
	w.commit(seed, "README", "init")
	w.run(seed, "push", "-q", "origin", "HEAD:main")
	return w
}

func (w *world) run(dir string, args ...string) string {
	w.t.Helper()
	out, err := w.git.Run(context.Background(), dir, args...)
	require.NoError(w.t, err, "git %v", args)
	return strings.TrimSpace(out)
}

func (w *world) commit(dir, file, msg string) string {
	w.t.Helper()
	require.NoError(w.t, os.WriteFile(filepath.Join(dir, file), []byte(msg+"\n"), 0o600))
	w.run(dir, "add", file)
	w.run(dir, "commit", "-q", "-m", msg)
	return w.run(dir, "rev-parse", "HEAD")
}

// remoteBranches is the remote's slop-bot branches and their tips.
func (w *world) remoteBranches() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	for _, line := range strings.Split(w.run(w.bare, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads/slop-bot/"), "\n") {
		if name, oid, ok := strings.Cut(line, " "); ok {
			out[name] = oid
		}
	}
	return out
}

// host is one slop-bot: its own clone, workspace, state.db and store, and
// the services the daemon builds over them.
type host struct {
	w     *world
	name  string
	store ident.StoreID
	clone string
	ws    string
	db    string

	st    *state.State
	names *branchnames.Service
	rv    *reviews.Service
	wts   *worktree.Manager
}

func (w *world) newHost(name string, store ident.StoreID) *host {
	w.t.Helper()
	h := w.newStoppedHost(name, store)
	h.start()
	return h
}

// newStoppedHost is a host with its clone, not yet started.
func (w *world) newStoppedHost(name string, store ident.StoreID) *host {
	w.t.Helper()
	h := &host{w: w, name: name, store: store, clone: filepath.Join(w.root, name, "app"),
		ws: filepath.Join(w.root, name, "workspace"), db: filepath.Join(w.root, name, "state.db")}
	w.run(w.root, "clone", "-q", w.bare, h.clone)
	w.t.Cleanup(h.stop)
	return h
}

func (h *host) start() {
	t := h.w.t
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	clk := clock.NewFake(clock.Real{}.Now())
	var err error
	h.st, err = state.Open(context.Background(), &state.Options{Path: h.db, Logger: logger, Clock: clk})
	require.NoError(t, err)
	var stores fixedStore
	if h.store != "" {
		stores = fixedStore(h.store)
	}
	h.names = branchnames.New(&branchnames.Options{Store: h.st.TicketBranches, Stores: stores, Logger: logger})
	repos := lookup{"app": {Name: "app", Path: h.clone}}
	h.rv = reviews.New(&reviews.Options{Store: h.st.Reviews, Agents: h.st.Agents, Names: h.names, Repos: repos,
		Git: h.w.git, Forges: oneForge{h.w.forge}, Logger: logger, Clock: clk})
	h.wts, err = worktree.NewManager(&worktree.Options{WorkspaceDir: h.ws, Repos: repos, Git: h.w.git, Reviews: h.rv, Names: h.names, Logger: logger})
	require.NoError(t, err)
}

func (h *host) stop() {
	if h.st == nil {
		return
	}
	h.rv.Close()
	_ = h.st.Close()
	h.st = nil
}

func (h *host) restart() {
	h.stop()
	h.start()
}

// begin starts an agent on ticket with a worktree of app, as the agent
// manager does.
func (h *host) begin(ticket ident.TicketID) *worktree.Worktree {
	t := h.w.t
	t.Helper()
	ctx := context.Background()
	wts, err := h.wts.Create(ctx, ticket, []string{"app"}, "app")
	require.NoError(t, err)
	require.Len(t, wts, 1)
	wt := wts[0]
	_, err = h.st.Agents.Create(ctx, &state.NewAgent{
		ID: ident.AgentID(h.name + "-" + string(ticket)), Ticket: ticket, Harness: "claude-code", Driver: "rpc",
		Pool: state.PoolNormal, State: state.StateStarting, TokenHash: control.HashToken(h.name),
		Worktrees: []state.Worktree{{Repo: wt.Repo, Path: wt.Path, Branch: wt.Branch, Primary: true}},
	})
	require.NoError(t, err)
	return wt
}

func (h *host) publish(ticket ident.TicketID, wt *worktree.Worktree) *worktree.Published {
	h.w.t.Helper()
	p, err := h.wts.Publish(context.Background(), ticket, wt, false)
	require.NoError(h.w.t, err)
	return p
}

// Two slop-bots with stores of their own share one remote, and each has a
// ticket 3. Neither's branch, push, review link or clean-up touches the
// other's, across a restart.
func TestTwoStoresTicketsOfOneNumberStayApartOnOneRemote(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld(t)
	a := w.newHost("a", "sa1b2c3d4e5")
	b := w.newHost("b", "sf6e5d4c3b2")

	wa, wb := a.begin("3"), b.begin("3")
	assert.Equal(t, "slop-bot/sa1b2c3d4e5/t3/work", wa.Branch)
	assert.Equal(t, "slop-bot/sf6e5d4c3b2/t3/work", wb.Branch)
	headA := w.commit(wa.Path, "a.txt", "a's work")
	headB := w.commit(wb.Path, "b.txt", "b's work")

	assert.Equal(t, []string{wa.Branch}, a.publish("3", wa).Pushed)
	assert.Equal(t, []string{wb.Branch}, b.publish("3", wb).Pushed)
	assert.Equal(t, map[string]string{wa.Branch: headA, wb.Branch: headB}, w.remoteBranches(), "neither push is over the other's")

	a.restart()
	b.restart()
	prefix, err := a.wts.Prefix(ctx, "3")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/sa1b2c3d4e5/t3/", prefix, "the names stay as chosen across a restart")
	again := w.commit(wa.Path, "a2.txt", "more of a's work")
	assert.Equal(t, []string{wa.Branch}, a.publish("3", wa).Pushed)

	const prA, prB = "https://forge.example/o/app/pull/1", "https://forge.example/o/app/pull/2"
	w.forge.open(prA, wa.Branch, again)
	w.forge.open(prB, wb.Branch, headB)
	gotA, gotB := a.rv.Refresh(ctx, "3"), b.rv.Refresh(ctx, "3")
	require.Len(t, gotA, 1)
	require.Len(t, gotB, 1)
	assert.Equal(t, prA, gotA[0].URL)
	assert.True(t, gotA[0].Verified)
	assert.Equal(t, prB, gotB[0].URL)
	_, err = a.rv.Check(ctx, "3", prB)
	require.ErrorIs(t, err, reviews.ErrMismatch, "a's ticket 3 is never linked to b's PR")
	assert.NotContains(t, w.forge.askedAbout(), "", "no forge is asked about an empty branch")

	// a's PR merges; b's ticket 3 knows nothing of it.
	w.run(wa.Path, "push", "-q", "origin", wa.Branch+":main")
	w.forge.merge(prA)
	a.restart()
	gotA = a.rv.Refresh(ctx, "3")
	require.Len(t, gotA, 1)
	assert.Equal(t, string(forge.StateMerged), gotA[0].State)
	gotB = b.rv.Refresh(ctx, "3")
	require.Len(t, gotB, 1)
	assert.Equal(t, prB, gotB[0].URL)
	assert.Equal(t, string(forge.StateOpen), gotB[0].State)

	// a's ticket is done and cleaned up: its branch goes from a's clone; b's
	// stays everywhere, and b carries on.
	w.run(a.clone, "fetch", "-q", "origin")
	res := a.wts.Cleanup(ctx, "3", []*worktree.Worktree{wa})
	require.Len(t, res, 1)
	require.NoError(t, res[0].Err)
	assert.True(t, res[0].Removed, "%v", res[0].Reasons)
	assert.Empty(t, w.run(a.clone, "branch", "--list", "slop-bot/*"))
	assert.Equal(t, headB, w.remoteBranches()[wb.Branch])
	assert.DirExists(t, wb.Path)
	w.commit(wb.Path, "b2.txt", "more of b's work")
	assert.Equal(t, []string{wb.Branch}, b.publish("3", wb).Pushed)
}
