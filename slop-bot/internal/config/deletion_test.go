package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setting(c *Config, key string) Setting {
	for _, s := range c.Effective() {
		if s.Key == key {
			return s
		}
	}
	return Setting{}
}

func TestTheSafeDeletionSettingsAreOnUnlessTheFileTurnsThemOff(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	assert.True(t, c.SafeLinkedDeletion())
	assert.True(t, c.SafeGitHubDeletion())
	assert.Equal(t, Setting{Key: KeySafeLinkedDeletion, Value: "true", Source: FromDefault}, setting(c, KeySafeLinkedDeletion), "a guard in place needs no note")
	assert.Equal(t, Setting{Key: KeySafeGitHubDeletion, Value: "true", Source: FromDefault}, setting(c, KeySafeGitHubDeletion))

	off, err := parse(t, "ticketing: {safe_linked_ticket_deletion: false, safe_github_backed_ticket_deletion: false}\n")
	require.NoError(t, err)
	assert.False(t, off.SafeLinkedDeletion())
	assert.False(t, off.SafeGitHubDeletion())
	assert.Equal(t, Setting{Key: KeySafeLinkedDeletion, Value: "false", Source: FromFile, Note: "deleting a ticket others wait on unblocks them"}, setting(off, KeySafeLinkedDeletion))
	assert.Equal(t, "deleting a GitHub issue's ticket deletes slop-bot's copy only", setting(off, KeySafeGitHubDeletion).Note)
}

func TestTheWorkflowDefaultIsANoteSettingAndOverride(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	assert.Equal(t, Setting{Key: KeyWorkflowEnabled, Value: "false", Source: FromDefault, Note: "new tickets the user files start outside the team workflow; agent tickets follow the one they were filed from"}, setting(c, KeyWorkflowEnabled))

	on, err := parse(t, "workflow: {enabled: true}\n")
	require.NoError(t, err)
	assert.Equal(t, Setting{Key: KeyWorkflowEnabled, Value: "true", Source: FromFile, Note: "new tickets the user files start in the team workflow; agent tickets follow the one they were filed from"}, setting(on, KeyWorkflowEnabled))
	o, err := on.WithSwitchOverrides(map[string]bool{KeyWorkflowEnabled: false})
	require.NoError(t, err)
	assert.False(t, o.Workflow.Enabled)
	assert.Equal(t, Override, setting(o, KeyWorkflowEnabled).Source)
	assert.True(t, o.FileSwitch(KeyWorkflowEnabled))
	assert.True(t, on.Workflow.Enabled, "the config overridden is unchanged")
}

func TestADeletionOverrideStandsOverTheFileAndLeavesItAlone(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	o, err := c.WithSwitchOverrides(map[string]bool{KeySafeLinkedDeletion: false})
	require.NoError(t, err)
	assert.False(t, o.SafeLinkedDeletion())
	assert.True(t, o.SafeGitHubDeletion())
	assert.Equal(t, Override, setting(o, KeySafeLinkedDeletion).Source)
	assert.Equal(t, FromDefault, setting(o, KeySafeGitHubDeletion).Source)
	assert.True(t, o.FileSwitch(KeySafeLinkedDeletion), "the file's value is still known")
	assert.True(t, c.SafeLinkedDeletion(), "the config overridden is unchanged")

	_, err = c.WithSwitchOverrides(map[string]bool{"ticketing.system": false})
	require.ErrorIs(t, err, ErrInvalidSwitchOverride)
}

func TestAReloadAppliesTheSafeDeletionSettings(t *testing.T) {
	t.Parallel()
	c, err := parse(t, reloadBase)
	require.NoError(t, err)
	next, err := parse(t, reloadBase+"ticketing: {safe_github_backed_ticket_deletion: false}\n")
	require.NoError(t, err)
	r, err := c.Reload(next)
	require.NoError(t, err)
	assert.Equal(t, []Change{{Key: KeySafeGitHubDeletion, What: Changed, Old: "true", New: "false"}}, r.Applied)
	assert.Empty(t, r.Pending)
	assert.False(t, r.Running.SafeGitHubDeletion())
	assert.True(t, r.Running.SafeLinkedDeletion())

	// workflow.enabled is applied live too: changing it never rewrites the
	// workflow rows existing tickets already have.
	room := reloadBase + "concurrency: {max_live: 20}\n"
	w, err := parse(t, room)
	require.NoError(t, err)
	wn, err := parse(t, room+"workflow: {enabled: true}\n")
	require.NoError(t, err)
	r, err = w.Reload(wn)
	require.NoError(t, err)
	assert.Equal(t, []Change{{Key: KeyWorkflowEnabled, What: Changed, Old: "false", New: "true"}}, r.Applied)
	require.Len(t, r.Pending, 1)
	assert.Equal(t, "autonomy.budget", r.Pending[0].Key)
	assert.True(t, r.Running.Workflow.Enabled)

	// An override isn't carried into the file config a reload makes: the
	// live config puts it back over the result.
	o, err := c.WithSwitchOverrides(map[string]bool{KeySafeLinkedDeletion: false})
	require.NoError(t, err)
	r, err = o.Reload(next)
	require.NoError(t, err)
	assert.True(t, r.Running.SafeLinkedDeletion())
	assert.Equal(t, FromDefault, setting(r.Running, KeySafeLinkedDeletion).Source)
}
