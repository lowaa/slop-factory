package remote

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

// An old server's empty id is passed on, for the caller to keep to the old
// branch names; a malformed one never reaches a branch name.
func TestCheckedStore(t *testing.T) {
	t.Parallel()
	got, err := checkedStore("")
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = checkedStore("s0a1b2c3d4e")
	require.NoError(t, err)
	assert.Equal(t, ident.StoreID("s0a1b2c3d4e"), got)
	for _, bad := range []ident.StoreID{"t0a1b2c3d4e", "s0a1/../x", "S0A1B2C3D4E"} {
		_, err = checkedStore(bad)
		assert.ErrorIs(t, err, ident.ErrInvalidID, bad)
	}
}
