package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/harness/fake"
	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/gitx/gitxtest"
	"github.com/lowaa/slop-factory/slop-bot/internal/tickets/ticketservertest"
)

// repoHost is a host with its own clone of the repo app, whose remote the
// others share.
type repoHost struct {
	*host
	ws string
}

func newRepoHost(t *testing.T, srv *ticketservertest.Server, name, remote string) *repoHost {
	t.Helper()
	h := newHarness(t)
	machine := machineID(t, h)
	repo, ws := filepath.Join(h.home, "app"), filepath.Join(h.home, "ws")
	git := gitxtest.New(t)
	_, err := git.Run(t.Context(), h.home, "clone", "-q", remote, repo)
	require.NoError(t, err)
	// The daemon commits --wip's work as whoever the repo's git says, and
	// not every machine has a global identity.
	for key, val := range map[string]string{"user.name": "Ada", "user.email": "ada@example.com"} {
		_, err := git.Run(t.Context(), repo, "config", key, val)
		require.NoError(t, err)
	}
	cfg := serverConfig(name, srv.URL(), srv.TokenFile("ada", machine)) +
		"workspace_dir: " + ws + "\nrepos: [{name: app, path: " + repo + "}]\n"
	return &repoHost{host: &host{e2e: newE2EFrom(t, h, cfg, newFastClock()), name: name, machine: machine}, ws: ws}
}

func (h *repoHost) worktree(ticket string) string { return filepath.Join(h.ws, "t"+ticket+"-app") }

func (h *repoHost) git(dir string, args ...string) string {
	h.t.Helper()
	out, err := gitxtest.New(h.t).Run(h.t.Context(), dir, args...)
	require.NoError(h.t, err)
	return strings.TrimSpace(out)
}

func (h *repoHost) write(ticket, file, text string) {
	h.t.Helper()
	require.NoError(h.t, os.WriteFile(filepath.Join(h.worktree(ticket), file), []byte(text), 0o600))
}

func (h *repoHost) commit(ticket, file, text string) {
	h.t.Helper()
	h.write(ticket, file, text)
	h.git(h.worktree(ticket), "add", file)
	h.git(h.worktree(ticket), "commit", "-q", "-m", "Add "+file)
}

// The whole of retiring a host: its tickets are worked on the other one,
// from the branches it pushed, and nothing of theirs is lost on the way.
func TestADrainedHostsTicketsGoToTheOtherHost(t *testing.T) {
	t.Parallel()
	remote := filepath.Join(realTempDir(t), "remote")
	gitRepo(t, remote)
	srv := ticketservertest.New(t)
	den := newRepoHost(t, srv, "den", remote)
	clean := den.create("Add export", "--repo", "app").ID
	s1, agent := den.works(clean)
	dirty := den.create("Add import", "--repo", "app").ID
	s2, _ := den.works(dirty)
	den.commit(clean, "export.go", "package export\n")
	den.agent(s1, "ask", "CSV or XLSX?")
	den.do(s1, fake.CmdTurnEnd)
	den.commit(dirty, "import.go", "package imports\n")
	den.write(dirty, "notes", "half done\n")
	den.agent(s2, "ask", "Which columns?")
	den.do(s2, fake.CmdTurnEnd)

	// The other host is there only once den has both tickets.
	attic := newRepoHost(t, srv, "attic", remote)
	// Branches are named with the server's store id, which both hosts get.
	store := strings.TrimSuffix(den.git(den.worktree(dirty), "branch", "--show-current"), "t"+dirty+"/work")
	require.Regexp(t, `^slop-bot/s[0-9a-f]{10}/$`, store)
	assert.NotZero(t, den.h.run(t, "drain", "--move"), "one of them stays")
	out := den.h.out.String()
	assert.Contains(t, out, "ticket "+clean+" is off this host, and waits for one that can work it; pushed app "+store+"t"+clean+"/work")
	assert.Contains(t, out, "ticket "+dirty+" stays: ")
	assert.Contains(t, out, "1 untracked file (--wip commits and pushes it)")
	assert.NoDirExists(t, den.worktree(clean))
	assert.DirExists(t, den.worktree(dirty))

	branch := store + "t" + clean + "/work"
	s, err := attic.ctl.Next(attic.ctx())
	require.NoError(t, err)
	kick, err := s.Expect(attic.ctx(), fake.RepUser)
	require.NoError(t, err)
	assert.Contains(t, kick.Text, "Agent "+agent+" worked it there")
	assert.Contains(t, kick.Text, "CSV or XLSX?")
	// What the handover says to run brings the work back.
	take := "git fetch origin && git switch -C " + branch + " origin/" + branch
	require.Contains(t, kick.Text, take)
	attic.git(attic.worktree(clean), "fetch", "-q", "origin")
	assert.Equal(t, branch, attic.git(attic.worktree(clean), "branch", "--show-current"),
		"the other host names the ticket's branch as this one did")
	attic.git(attic.worktree(clean), "switch", "-q", "-C", branch, "origin/"+branch)
	assert.FileExists(t, filepath.Join(attic.worktree(clean), "export.go"))
	assert.Equal(t, "attic", den.h.ticket(t, "ticket", "show", clean).WorkedOn)

	moved := den.h.ok(t, "ticket", "move", dirty, "--off-host", "--wip")
	assert.Contains(t, moved, "ticket "+dirty+" is off this host")
	attic.await(api.EventSpawned, func(ev *api.Event) bool { return ev.Ticket == dirty })
	assert.Contains(t, attic.git(attic.worktree(clean), "ls-remote", "origin"), "refs/heads/"+store+"t"+dirty+"/work")
	assert.Contains(t, den.h.ok(t, "drain", "--move"), "has no tickets to move")

	den.h.ok(t, "uncordon")
	den.fence()
	assert.Equal(t, map[string]int{clean: 1, dirty: 1}, map[string]int{clean: den.spawned()[clean], dirty: den.spawned()[dirty]})
}

func TestMoveOffHostFlags(t *testing.T) {
	t.Parallel()
	e := newE2E(t)
	for _, args := range [][]string{
		{"ticket", "move", "1", "--off-host", "--harness", "pi"},
		{"ticket", "move", "1", "--off-host", "--model", "x"},
		{"ticket", "move", "1", "--harness", "pi", "--wip"},
		{"drain", "--wip"},
	} {
		assert.Equal(t, exitUsage, e.h.run(t, args...), "%v", args)
	}
	assert.Nil(t, e.status().Host, "nothing was drained")
	assert.NotZero(t, e.h.run(t, "ticket", "move", "1", "--off-host"))
	assert.Contains(t, e.h.err.String(), "no other host shares")
}
