package cli

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness/fake"
)

// A ticket needing a gpu waits on a host without one, and says why wherever
// tickets are shown, until a reload says the host has one.
func TestATicketNeedingAGPUWaitsForTheHostToProvideOne(t *testing.T) {
	t.Parallel()
	e := newE2EWithConfig(t, "user: ada\nhost: {name: monopoly}\n")
	why := "needs gpu; this host provides host:monopoly"
	gpu := e.h.ticket(t, "ticket", "create", "--title", "Render the scan", "--need", "gpu", "--assign")
	assert.Equal(t, []string{"gpu"}, gpu.Needs)
	assert.Equal(t, why, gpu.UnmetNeeds)
	// The pass that starts the newer ticket has passed the older one over.
	plain := e.h.ticket(t, "ticket", "create", "--title", "Ordinary", "--need", "host:monopoly", "--assign")
	assert.Equal(t, plain.ID, e.await(api.EventSpawned, nil).Ticket)
	s, err := e.ctl.Next(e.ctx())
	require.NoError(t, err)

	shown := e.h.ok(t, "ticket", "show", gpu.ID)
	assert.Contains(t, shown, "- needs: gpu\n")
	assert.Contains(t, shown, "- **won't start here:** "+why)
	assert.Contains(t, e.h.ok(t, "ticket", "list"), "needs:gpu,not-here")
	assert.Contains(t, e.h.ok(t, "status"), "waiting for another host:\n  "+gpu.ID+" Render the scan: "+why)
	assert.NotContains(t, e.h.ok(t, "ticket", "show", plain.ID), "won't start here")

	// Its agent may say what a follow-up needs, not which host runs it.
	_, err = s.Expect(e.ctx(), fake.RepUser)
	require.NoError(t, err)
	e.do(s, fake.CmdTurnStart)
	r := e.agent(s, "ticket", "create", "--title", "follow-up", "--need", "gpu", "--json")
	var filed api.Ticket
	require.NoError(t, json.Unmarshal([]byte(r.Stdout), &filed))
	assert.Equal(t, []string{"gpu"}, filed.Needs, "nor does it inherit the pin")
	refused, err := s.Do(e.ctx(), fake.Command{Cmd: fake.CmdRun, Argv: []string{"/usr/bin/env", fakeReexec + "=", cliReexec + "=1", e.self,
		"ticket", "set", filed.ID, "--need", "host:monopoly"}})
	require.NoError(t, err)
	assert.Equal(t, exitNoPerm, refused.Code)
	assert.Contains(t, refused.Stderr, "only the user may pin a ticket to a host")

	require.NoError(t, os.WriteFile(e.h.config, []byte("user: ada\nhost: {name: monopoly, provides: [gpu]}\n"), 0o600))
	assert.Contains(t, e.h.ok(t, "config", "reload"), "host host:monopoly → gpu, host:monopoly")
	assert.Equal(t, gpu.ID, e.await(api.EventSpawned, nil).Ticket)
	assert.NotContains(t, e.h.ok(t, "status"), "waiting for another host")

	cleared := e.h.ticket(t, "ticket", "set", filed.ID, "--need", "")
	assert.Empty(t, cleared.Needs)
}
