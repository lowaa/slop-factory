package worktree

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/forge"
)

// The branch a ticket's worktree was on is where its work is, whatever its PR
// says or whether anyone can be asked: a deleted worktree comes back on it.
func TestADeletedWorktreeComesBackOnItsOwnBranch(t *testing.T) {
	t.Parallel()
	const branch = "slop-bot/t3/work"
	for name, arrange := range map[string]func(f *fixture, wt *Worktree){
		"the forge can't be reached": func(f *fixture, wt *Worktree) {
			f.commit(wt.Path, "a", "work")
			f.forge.err = errors.New("dial tcp: no route to host")
		},
		"its first PR merged and more was committed": func(f *fixture, wt *Worktree) {
			f.review(branch, forge.StateMerged, f.commit(wt.Path, "a", "the merged PR"))
			f.commit(wt.Path, "b", "a follow-up, not pushed")
		},
		"it was rebased and not pushed yet": func(f *fixture, wt *Worktree) {
			f.review(branch, forge.StateOpen, f.commit(wt.Path, "a", "as pushed"))
			f.run(wt.Path, "commit", "-q", "--amend", "-m", "as rebased")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "a")
			wt := f.create("3", []string{"a"}, "a")[0]
			arrange(f, wt)
			tip := f.run(wt.Path, "rev-parse", "HEAD")
			require.NoError(t, os.RemoveAll(wt.Path))

			got, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
			require.NoError(t, err)
			assert.Equal(t, branch, got[0].Branch)
			assert.Equal(t, tip, f.run(got[0].Path, "rev-parse", "HEAD"))
		})
	}
}

// A first checkout that fails (a full disk, a broken filter) leaves the branch
// it cut. Once the cause is gone, the next try works.
func TestAFailedFirstCheckoutCanBeTriedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "a")
	repo := f.repos["a"]
	f.write(repo, ".gitattributes", "filtered filter=broken\n")
	f.write(repo, "filtered", "x\n")
	f.run(repo, "add", "-A")
	f.run(repo, "commit", "-q", "-m", "a filtered file")
	f.run(repo, "push", "-q", "origin", "HEAD:main")
	f.run(repo, "config", "filter.broken.smudge", "false")
	f.run(repo, "config", "filter.broken.required", "true")
	_, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.Error(t, err)

	f.run(repo, "config", "filter.broken.smudge", "cat")
	got, err := f.m.Create(context.Background(), "3", []string{"a"}, "a")
	require.NoError(t, err)
	assert.Equal(t, "slop-bot/t3/work", got[0].Branch)
}
