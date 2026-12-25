package worktree

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/testexec"
	"github.com/lowaa/slop-factory/harness/testwait"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
)

// blockHookIn installs a post-checkout hook in repo that, in the worktree
// at dir only, signals and then blocks until its git is killed. It returns
// once the hook is running there.
func blockHookIn(t *testing.T, repo, dir string, start func()) {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "ready")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	// The hook keeps the FIFO open: on macOS, a reader woken only after the
	// writer has closed can wait for ever.
	testexec.WriteScript(t, hook, "#!/bin/sh\ncase \"$PWD\" in\n"+dir+") exec 3> "+fifo+"; echo ready >&3; exec sleep 300 ;;\nesac\n")
	go start()
	fh, err := os.Open(fifo) // #nosec G304 -- the test's own FIFO
	require.NoError(t, err)
	_, _ = fh.Read(make([]byte, 8))
	_ = fh.Close()
}

// The repo lock covers only git's changes to the worktree admin dirs. One
// ticket's hook that never returns mustn't stall another ticket on the
// same repo: its create, a new branch, a check or a cleanup.
func TestABlockedHookDoesNotStallOtherTicketsOnTheRepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	repo := f.repos["a"]
	other := f.create("71", []string{"a"}, "a")[0]
	done := f.create("72", []string{"a"}, "a")[0]

	stuck, unstick := context.WithCancel(context.Background())
	defer unstick()
	created := make(chan error, 1)
	blockHookIn(t, repo, filepath.Join(f.ws, "t70-a"), func() {
		_, err := f.m.Create(stuck, "70", []string{"a"}, "a")
		created <- err
	})

	// A safety net, never a synchronisation: past it, the lock stalled them.
	ctx := testwait.Context(t, "the other tickets' worktrees, which a stuck hook must not hold up")
	_, err := f.m.Create(ctx, "73", []string{"a"}, "a")
	require.NoError(t, err, "a create waited on the stuck hook")
	_, err = f.m.Check(ctx, "72", done)
	require.NoError(t, err, "a check waited on the stuck hook")
	r := f.m.Cleanup(ctx, "72", []*Worktree{done})[0]
	require.NoError(t, r.Err, "a cleanup waited on the stuck hook")
	assert.True(t, r.Removed)

	// Its own hooks are blocked too, so the new branch's hook is let off.
	testexec.WriteScript(t, filepath.Join(repo, ".git", "hooks", "post-checkout"), "#!/bin/sh\nexit 0\n")
	_, err = f.m.NewBranch(ctx, other, "second")
	require.NoError(t, err, "a new branch waited on the stuck hook")

	unstick()
	require.ErrorIs(t, <-created, context.Canceled)
}

// Check changes nothing: a deleted worktree's detached commits are
// reported as Cleanup would see them, without the rescue branch Cleanup
// makes.
func TestCheckChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("74", []string{"a"}, "a")[0]
	f.run(wt.Path, "switch", "-q", "--detach")
	head := f.commit(wt.Path, "work", "detached")
	require.NoError(t, os.RemoveAll(wt.Path))
	refs := f.run(wt.RepoPath, "for-each-ref")

	found, err := f.m.Check(context.Background(), "74", wt)
	require.NoError(t, err)
	reasons := found.Reasons
	assert.Equal(t, []ReasonKind{Unpushed}, kinds(reasons))
	assert.Contains(t, reasons[0].Detail, head)
	assert.Equal(t, refs, f.run(wt.RepoPath, "for-each-ref"), "Check made a ref")

	// Cleanup agrees: it saves them to a branch, and keeps that.
	r := f.m.Cleanup(context.Background(), "74", []*Worktree{wt})[0]
	require.NoError(t, r.Err)
	assert.False(t, r.Removed)
	assert.Equal(t, []ReasonKind{Unpushed}, kinds(r.Reasons))
	assert.True(t, f.branchExists("a", "slop-bot/t74/detached-"+head))
}

// The checkout runs after the add, outside the lock, so a crash between
// them leaves a worktree locked mid-checkout: the next Create finishes it.
func TestCreateFinishesAnInterruptedCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	path := filepath.Join(f.ws, "t75-a")
	f.run(f.repos["a"], "worktree", "add", "-q", "--no-checkout", "--lock", "--reason", lockPopulating,
		"--no-track", "-b", "slop-bot/t75/work", path, "origin/main")

	wt := f.create("75", []string{"a"}, "a")[0]
	assert.Equal(t, "slop-bot/t75/work", wt.Branch)
	assert.FileExists(t, filepath.Join(path, "README"))
	assert.Empty(t, f.run(path, "status", "--porcelain"))
	assert.NotContains(t, f.run(f.repos["a"], "worktree", "list", "--porcelain"), "locked")
}

// A checkout that fails is rolled back: a half-made worktree, all its
// files deleted in git's eyes, is never handed out.
func TestAFailedCheckoutLeavesNoWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	repo := f.repos["a"]
	f.write(repo, ".gitattributes", "* filter=boom\n")
	f.run(repo, "add", ".gitattributes")
	f.run(repo, "commit", "-q", "-m", "attributes")
	f.run(repo, "push", "-q", "origin", "main")
	f.run(repo, "config", "filter.boom.smudge", "false")
	f.run(repo, "config", "filter.boom.required", "true")

	wts, err := f.m.Create(context.Background(), "76", []string{"a"}, "a")
	require.Error(t, err)
	assert.Empty(t, wts)
	assert.False(t, onDisk(t, filepath.Join(f.ws, "t76-a")))
	assert.NotContains(t, f.run(repo, "worktree", "list"), "t76-a")
}

// post-checkout runs as `git worktree add` runs it: in the new worktree,
// told the null commit, the new HEAD, and that it was a branch checkout.
func TestPostCheckoutRunsAsGitWouldRunIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	repo := f.repos["a"]
	log := filepath.Join(f.root, "hook.log")
	testexec.WriteScript(t, filepath.Join(repo, ".git", "hooks", "post-checkout"),
		"#!/bin/sh\necho \"$PWD $*\" >> "+log+"\n")
	wt := f.create("77", []string{"a"}, "a")[0]

	b, err := os.ReadFile(log) // #nosec G304 -- the test's own file
	require.NoError(t, err)
	head := f.run(wt.Path, "rev-parse", "HEAD")
	assert.Equal(t, wt.Path+" 0000000000000000000000000000000000000000 "+head+" 1\n", string(b))
}

// Cleanup's checks run unlocked; a worktree that changes before the
// re-check under the lock isn't removed on what the checks saw.
func TestCleanupRechecksAWorktreeThatChangedUnderIt(t *testing.T) {
	t.Parallel()
	for name, settles := range map[string]bool{"settles": true, "keeps changing": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			wt := f.create("78", []string{"a"}, "a")[0]
			f.run(wt.Path, "switch", "-q", "--detach")
			changes := 0
			f.m.beforeRecheck = func() {
				if settles && changes > 0 {
					return
				}
				changes++
				// A commit on the detached HEAD, which the checks didn't
				// see. Kept changing, each is pushed, so every check finds
				// nothing at risk and only the re-check stops the removal.
				f.commit(wt.Path, fmt.Sprint("late", changes), "late")
				if !settles {
					f.run(wt.Path, "push", "-q", "origin", fmt.Sprintf("HEAD:refs/heads/late%d", changes))
				}
			}

			r := f.m.Cleanup(context.Background(), "78", []*Worktree{wt})[0]
			assert.False(t, r.Removed)
			assert.True(t, onDisk(t, wt.Path))
			if settles {
				require.NoError(t, r.Err)
				assert.Equal(t, []ReasonKind{Unpushed}, kinds(r.Reasons), "the second check sees the commit")
			} else {
				require.ErrorIs(t, r.Err, ErrChanged)
				assert.Equal(t, recheckTries, changes)
			}
		})
	}
}

// One operation finds the repo's common dir once, however many steps it
// takes (STORE-13).
func TestACleanupFindsTheCommonDirOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("79", []string{"a"}, "a")[0]
	rec := &gitRecorder{}
	g, err := gitx.New(&gitx.Options{Bin: "git", Env: gitxtest.Env(t), Logger: slog.New(rec)})
	require.NoError(t, err)
	m, err := NewManager(&Options{WorkspaceDir: f.ws, Repos: f.repos, Git: g, Reviews: f.forge, Names: f.names, Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)

	r := m.Cleanup(context.Background(), "79", []*Worktree{wt})[0]
	require.NoError(t, r.Err)
	require.True(t, r.Removed)
	assert.Equal(t, 1, rec.count("rev-parse --path-format=absolute --git-common-dir"))
}

// Scan finds the ticket worktrees in the workspace, whatever records them,
// and nothing else there.
func TestScanFindsTheTicketWorktreesInTheWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a", "b", "my-repo")
	a := f.create("80", []string{"a"}, "a")[0]
	b := f.create("81", []string{"a", "b"}, "b")[1]
	// A path-safe ticket id has no '-', so a repo's own '-' doesn't confuse the name.
	hyphened := f.create("88", []string{"my-repo"}, "my-repo")[0]
	for _, dir := range []string{
		"t82-a",       // a directory of the user's, not a worktree
		"t83-unknown", // a repo the lookup doesn't have
		"notes",
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(f.ws, dir), 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.ws, ".t84-a.resume"), []byte("{}"), 0o600))

	got, err := f.m.Scan(context.Background())
	require.NoError(t, err)
	var paths []string
	for _, w := range got {
		paths = append(paths, w.Path)
		assert.NotEmpty(t, w.RepoPath)
		assert.Equal(t, TicketBranches("", w.Ticket)+FirstBranch, w.Branch)
	}
	assert.ElementsMatch(t, []string{a.Path, filepath.Join(f.ws, "t81-a"), b.Path, hyphened.Path}, paths)
}

// A worktree the user removed and git forgot (`git worktree prune`) is no
// worktree at all: Cleanup has nothing to remove but its safe branches.
func TestCleanupOfAWorktreeGitNoLongerKnows(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	wt := f.create("85", []string{"a"}, "a")[0]
	require.NoError(t, os.RemoveAll(wt.Path))
	f.run(wt.RepoPath, "worktree", "prune")

	r := f.m.Cleanup(context.Background(), "85", []*Worktree{wt})[0]
	require.NoError(t, r.Err)
	assert.True(t, r.Removed)
	assert.False(t, f.branchExists("a", "slop-bot/t85/work"))
}

// A repo whose path has gone is left out of a scan, not fatal to it: the
// other repos' worktrees still need sweeping.
func TestScanSkipsARepoGitCannotRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a", "b")
	a := f.create("86", []string{"a"}, "a")[0]
	f.create("87", []string{"b"}, "b")
	require.NoError(t, os.Rename(f.repos["b"], f.repos["b"]+".moved"))

	got, err := f.m.Scan(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, a.Path, got[0].Path)
}

// gitRecorder is a slog handler keeping each git command gitx logs.
type gitRecorder struct {
	mu   sync.Mutex
	cmds []string
}

func (r *gitRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *gitRecorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *gitRecorder) WithGroup(string) slog.Handler            { return r }

func (r *gitRecorder) Handle(_ context.Context, rec slog.Record) error {
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key == "args" {
			if args, ok := a.Value.Any().([]string); ok {
				r.mu.Lock()
				r.cmds = append(r.cmds, strings.Join(args, " "))
				r.mu.Unlock()
			}
		}
		return true
	})
	return nil
}

func (r *gitRecorder) count(cmd string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.cmds {
		if c == cmd {
			n++
		}
	}
	return n
}
