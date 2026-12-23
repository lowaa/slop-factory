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
	assert.Equal(t, Setting{Key: KeySafeLinkedDeletion, Value: "true", Source: FromDefault, Note: "deleting a ticket others wait on is refused"}, setting(c, KeySafeLinkedDeletion))
	assert.Equal(t, Setting{Key: KeySafeGitHubDeletion, Value: "true", Source: FromDefault,
		Note: "deleting a GitHub issue's ticket is refused: close the issue on GitHub"}, setting(c, KeySafeGitHubDeletion))

	off, err := parse(t, "ticketing: {safe_linked_ticket_deletion: false, safe_github_backed_ticket_deletion: false}\n")
	require.NoError(t, err)
	assert.False(t, off.SafeLinkedDeletion())
	assert.False(t, off.SafeGitHubDeletion())
	assert.Equal(t, Setting{Key: KeySafeLinkedDeletion, Value: "false", Source: FromFile, Note: "deleting a ticket others wait on unblocks them"}, setting(off, KeySafeLinkedDeletion))
	assert.Equal(t, "deleting a GitHub issue's ticket deletes slop-bot's copy only", setting(off, KeySafeGitHubDeletion).Note)
}

func TestADeletionOverrideStandsOverTheFileAndLeavesItAlone(t *testing.T) {
	t.Parallel()
	c, err := parse(t, "")
	require.NoError(t, err)
	o, err := c.WithDeletionOverrides(map[string]bool{KeySafeLinkedDeletion: false})
	require.NoError(t, err)
	assert.False(t, o.SafeLinkedDeletion())
	assert.True(t, o.SafeGitHubDeletion())
	assert.Equal(t, Override, setting(o, KeySafeLinkedDeletion).Source)
	assert.Equal(t, FromDefault, setting(o, KeySafeGitHubDeletion).Source)
	assert.True(t, o.FileDeletion(KeySafeLinkedDeletion), "the file's value is still known")
	assert.True(t, c.SafeLinkedDeletion(), "the config overridden is unchanged")

	_, err = c.WithDeletionOverrides(map[string]bool{"ticketing.system": false})
	require.ErrorIs(t, err, ErrInvalidDeletionOverride)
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

	// An override isn't carried into the file config a reload makes: the
	// live config puts it back over the result.
	o, err := c.WithDeletionOverrides(map[string]bool{KeySafeLinkedDeletion: false})
	require.NoError(t, err)
	r, err = o.Reload(next)
	require.NoError(t, err)
	assert.True(t, r.Running.SafeLinkedDeletion())
	assert.Equal(t, FromDefault, setting(r.Running, KeySafeLinkedDeletion).Source)
}
