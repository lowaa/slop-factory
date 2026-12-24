package config

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two sample repos set their own defaults; a third inherits.
const workflowRepos = `repos:
  - {name: trial, path: /src/trial, workflow: {enabled: true}}
  - {name: quiet, path: /src/quiet, workflow: {enabled: false}}
  - {name: plain, path: /src/plain}
`

func TestARepoWorkflowDefaultWinsOverTheGlobalOneEitherWay(t *testing.T) {
	t.Parallel()
	for _, global := range []bool{false, true} {
		yml := workflowRepos
		source := FromDefault
		if global {
			yml += "workflow: {enabled: true}\n"
			source = FromFile
		}
		c, err := parse(t, yml)
		require.NoError(t, err)
		assert.Equal(t, WorkflowDefault{On: true, Source: FromRepo, Repo: "trial"}, c.WorkflowDefaultFor("trial"), "global %v", global)
		assert.Equal(t, WorkflowDefault{On: false, Source: FromRepo, Repo: "quiet"}, c.WorkflowDefaultFor("quiet"), "global %v", global)
		inherit := WorkflowDefault{On: global, Source: source}
		assert.Equal(t, inherit, c.WorkflowDefaultFor("plain"), "a repo without its own inherits")
		assert.Equal(t, inherit, c.WorkflowDefaultFor(""), "no repo inherits")
		assert.Equal(t, inherit, c.WorkflowDefaultFor("elsewhere"), "a repo this host doesn't have inherits")
		assert.True(t, c.WorkflowDefaultsOn(), "trial's default is on")
	}
}

func TestTheInheritedWorkflowDefaultNamesTheSettingsOverride(t *testing.T) {
	t.Parallel()
	c, err := parse(t, workflowRepos)
	require.NoError(t, err)
	o, err := c.WithSwitchOverrides(map[string]bool{KeyWorkflowEnabled: true})
	require.NoError(t, err)
	assert.Equal(t, WorkflowDefault{On: true, Source: Override}, o.WorkflowDefaultFor("plain"))
	assert.Equal(t, WorkflowDefault{On: false, Source: FromRepo, Repo: "quiet"}, o.WorkflowDefaultFor("quiet"),
		"the Settings switch is the global default, under a repo's own")
}

func TestNoRepoDefaultsLeaveTheWorkflowDefaultAsItWas(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "repos: [{name: plain, path: /src/plain}]\n")
	require.NoError(t, err)
	assert.Equal(t, WorkflowDefault{On: false, Source: FromDefault}, c.WorkflowDefaultFor("plain"))
	assert.False(t, c.WorkflowDefaultsOn())
	off, err := parse(t, "repos: [{name: quiet, path: /src/quiet, workflow: {enabled: false}}]\n")
	require.NoError(t, err)
	assert.False(t, off.WorkflowDefaultsOn(), "a repo's default off starts nothing")
	for _, bad := range []string{
		"repos: [{name: a, path: /src/a, workflow: {enabled: inherit}}]",
		"repos: [{name: a, path: /src/a, workflow: {enable: true}}]",
		"repos: [{name: a, path: /src/a, workflow: {enabled: true, lead_instructions: x}}]",
	} {
		_, err := parse(t, bad)
		require.Error(t, err, bad)
	}
}

// A repo's workflow default is read only when a ticket is filed, so a
// reload sets, flips or removes it under agents working in the repo, and
// with GitHub ticketing without a restart.
func TestARepoWorkflowDefaultReloadsUnderAgents(t *testing.T) {
	t.Parallel()
	for _, ticketing := range []string{"", "ticketing: {system: github}\nrepos: [{name: trial, path: /src/trial, project: o/trial%s}]\n"} {
		yml := func(workflow string) string {
			if ticketing == "" {
				return "repos: [{name: trial, path: /src/trial" + workflow + "}]\n"
			}
			return fmt.Sprintf(ticketing, workflow)
		}
		c, err := parse(t, yml(", workflow: {enabled: true}"))
		require.NoError(t, err)
		reset, err := parse(t, yml(""))
		require.NoError(t, err)
		r, err := c.Reload(reset)
		require.NoError(t, err, "reset to inheritance")
		assert.Equal(t, []Change{{Key: "repos.trial", What: Changed, Harmless: true}}, r.Applied)
		assert.Empty(t, r.Gone(KeyRepos))
		assert.Equal(t, WorkflowDefault{On: false, Source: FromDefault}, r.Running.WorkflowDefaultFor("trial"))
		off, err := parse(t, yml(", workflow: {enabled: false}"))
		require.NoError(t, err)
		r, err = r.Running.Reload(off)
		require.NoError(t, err)
		assert.Equal(t, WorkflowDefault{On: false, Source: FromRepo, Repo: "trial"}, r.Running.WorkflowDefaultFor("trial"))
	}
}

// Turning the workflow on by reload, with max_live left to derive, brings
// the role pools into it rather than refusing the reload.
func TestAReloadTurningTheWorkflowOnRederivesMaxLive(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	on, err := parse(t, "workflow: {enabled: true}\n")
	require.NoError(t, err)
	r, err := c.Reload(on)
	require.NoError(t, err)
	assert.Equal(t, on.Concurrency.MaxLive, r.Running.Concurrency.MaxLive)
	assert.Equal(t, Derived, setting(r.Running, KeyMaxLive).Source)
	r, err = r.Running.Reload(c)
	require.NoError(t, err)
	assert.Equal(t, c.Concurrency.MaxLive, r.Running.Concurrency.MaxLive, "and back")

	set, err := parse(t, "concurrency: {max_live: 12}\n")
	require.NoError(t, err)
	_, err = set.Reload(on)
	require.ErrorIs(t, err, ErrInvalidReload, "a max_live the file sets is kept, and checked")
}

// A repo's own default on brings the role pools into the slot total, and so
// into the derived max_live and the autonomy budget, as the global one does.
func TestARepoWorkflowDefaultCountsTheRolePools(t *testing.T) {
	t.Parallel()
	const pools = "concurrency: {max_active: 1, urgent: {max_active: 0}}\n"
	off, err := parse(t, pools+"repos: [{name: quiet, path: /src/quiet, workflow: {enabled: false}}]\n")
	require.NoError(t, err)
	assert.Equal(t, 1, off.Slots())
	on, err := parse(t, pools+"repos: [{name: trial, path: /src/trial, workflow: {enabled: true}}]\n")
	require.NoError(t, err)
	assert.Equal(t, 1+3*DefaultRoleMaxActive, on.Slots())
	assert.Equal(t, on.Slots(), on.Concurrency.MaxLive)
	r, err := off.Reload(on)
	require.NoError(t, err, "a reload turning a repo's default on re-derives max_live")
	assert.Equal(t, on.Slots(), r.Running.Concurrency.MaxLive)
}
