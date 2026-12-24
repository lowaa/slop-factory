package worktree

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/ticketing/ident"
)

// lookup is a repo lookup from a map.
type lookup map[string]string

func (l lookup) Repo(name string) (*config.Repo, bool) {
	p, ok := l[name]
	if !ok {
		return nil, false
	}
	return &config.Repo{Name: name, Path: p}, true
}

// fixture is a workspace, a Manager, and real repos, each cloned from a bare
// "remote" so pushed and unpushed mean what they do in production.
type fixture struct {
	t         *testing.T
	git       *gitx.Git
	root      string
	ws        string
	repos     lookup
	repoForge map[string]string
	m         *Manager
	forge     *fakeReviews
	names     *fakeNames
}

// fixtureRepos is the fixture's repo lookup, with a fake forge by default so
// the fake reviews service stands in for it; tests can override per repo.
type fixtureRepos struct {
	repos lookup
	forge map[string]string
}

func (r fixtureRepos) Repo(name string) (*config.Repo, bool) {
	repo, ok := r.repos.Repo(name)
	if !ok {
		return nil, false
	}
	repo.Forge = "fake"
	if f, ok := r.forge[name]; ok {
		repo.Forge = f
	}
	return repo, true
}

// fakeNames names every ticket's branches with store ("" for the names
// from before store ids), and keeps what is recorded.
type fakeNames struct {
	mu    sync.Mutex
	store ident.StoreID
	err   error
	// recorded is what Record was told: cut for the ticket.
	recorded map[string][]string
	seen     map[string][]string
}

func (n *fakeNames) Prefix(_ context.Context, ticket ident.TicketID) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return "", n.err
	}
	return TicketBranches(n.store, ticket), nil
}

func (n *fakeNames) Branches(_ context.Context, ticket ident.TicketID, repo string) (*Branches, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return nil, n.err
	}
	key := string(ticket) + " " + repo
	b := &Branches{Prefix: TicketBranches(n.store, ticket), Named: n.store != "", Cut: slices.Clone(n.recorded[key])}
	b.Recorded = append(slices.Clone(b.Cut), n.seen[key]...)
	for k, cut := range n.recorded {
		if other, r, _ := strings.Cut(k, " "); r == repo && other != string(ticket) {
			b.Foreign = append(b.Foreign, cut...)
		}
	}
	return b, nil
}

// see records branch as one ticket's worktree was seen on in repo, as the
// reconcile pass does (state's HowWorktree): seen, not cut for it.
func (n *fakeNames) see(ticket ident.TicketID, repo, branch string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen == nil {
		n.seen = map[string][]string{}
	}
	key := string(ticket) + " " + repo
	n.seen[key] = append(n.seen[key], branch)
}

// Record records branch as cut for ticket. As in state.db, a branch keeps
// how it was first learnt.
func (n *fakeNames) Record(_ context.Context, ticket ident.TicketID, repo, branch string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	key := string(ticket) + " " + repo
	if !slices.Contains(n.recorded[key], branch) && !slices.Contains(n.seen[key], branch) {
		n.recorded[key] = append(n.recorded[key], branch)
	}
	return nil
}

func (n *fakeNames) RecordSeen(_ context.Context, ticket ident.TicketID, repo, branch string) error {
	n.mu.Lock()
	err := n.err
	cut := slices.Contains(n.recorded[string(ticket)+" "+repo], branch)
	n.mu.Unlock()
	if err != nil || cut {
		return err
	}
	n.see(ticket, repo, branch)
	return nil
}

// fakeReviews answers with the reviews the test gives it, and records the
// branches it was asked about.
type fakeReviews struct {
	byBranch map[string]*forge.Review
	err      error
	asked    [][]string
	noForge  bool
}

func (r *fakeReviews) HasForge(context.Context, string) bool {
	return !r.noForge
}

func (r *fakeReviews) BranchReviews(_ context.Context, _ string, branches []string) (map[string]*forge.Review, error) {
	r.asked = append(r.asked, branches)
	if r.err != nil {
		return nil, r.err
	}
	return r.byBranch, nil
}

func newFixture(t *testing.T, names ...string) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fixture{t: t, git: gitxtest.New(t), root: root, ws: filepath.Join(root, "workspace"),
		repos: lookup{}, repoForge: map[string]string{}, forge: &fakeReviews{}, names: &fakeNames{recorded: map[string][]string{}}}
	for _, n := range names {
		f.repos[n] = f.newRepo(n)
	}
	f.m, err = NewManager(&Options{WorkspaceDir: f.ws, Repos: fixtureRepos{repos: f.repos, forge: f.repoForge}, Git: f.git,
		Reviews: f.forge, Names: f.names, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	return f
}

// newRepo makes remotes/<name>.git and its clone repos/<name>, with one
// commit on main pushed and origin/HEAD set, as after a real clone.
func (f *fixture) newRepo(name string) string {
	bare := filepath.Join(f.root, "remotes", name+".git")
	repo := filepath.Join(f.root, "repos", name)
	f.run(f.root, "init", "-q", "--bare", bare)
	f.run(f.root, "init", "-q", repo)
	// origin reads as a network remote (what a forge expects) while git
	// rewrites it to the local bare repo for fetch and push.
	remoteURL := "https://example.invalid/" + name + ".git"
	f.run(repo, "remote", "add", "origin", remoteURL)
	f.run(repo, "config", "url."+bare+".insteadOf", remoteURL)
	f.commit(repo, "README", "init")
	f.run(repo, "push", "-q", "-u", "origin", "main")
	f.run(repo, "remote", "set-head", "origin", "--auto")
	return repo
}

func (f *fixture) run(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.git.Run(context.Background(), dir, args...)
	require.NoError(f.t, err)
	return strings.TrimSpace(out)
}

func (f *fixture) write(dir, file, content string) {
	f.t.Helper()
	require.NoError(f.t, os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600))
}

func (f *fixture) commit(dir, file, msg string) string {
	f.t.Helper()
	f.write(dir, file, msg+"\n")
	f.run(dir, "add", file)
	f.run(dir, "commit", "-q", "-m", msg)
	return f.run(dir, "rev-parse", "HEAD")
}

func (f *fixture) create(ticket string, repos []string, primary string) []*Worktree {
	f.t.Helper()
	wts, err := f.m.Create(context.Background(), ticketID(ticket), repos, primary)
	require.NoError(f.t, err)
	return wts
}

func (f *fixture) branchExists(repo, branch string) bool {
	f.t.Helper()
	ok, err := f.m.branchExists(context.Background(), f.repos[repo], branch)
	require.NoError(f.t, err)
	return ok
}

func onDisk(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

func kinds(rs []Reason) []ReasonKind {
	out := make([]ReasonKind, len(rs))
	for i, r := range rs {
		out[i] = r.Kind
	}
	return out
}

// forget drops every recorded branch: the ticket's branches are then as a
// slop-bot from before ticket_branches left them, which nothing recorded.
func (n *fakeNames) forget() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.recorded = map[string][]string{}
	n.seen = map[string][]string{}
}
