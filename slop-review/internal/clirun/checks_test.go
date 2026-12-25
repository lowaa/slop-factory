package clirun

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChecks_NilOpensNothing(t *testing.T) {
	var none *Checks
	assert.Empty(t, none.Writable())
	assert.Empty(t, none.Env())
}

func TestChecks(t *testing.T) {
	c := &Checks{WritableRoots: []string{"/cache"}, TempDir: "/scratch"}
	assert.Equal(t, []string{"/cache", "/scratch"}, c.Writable())
	assert.Equal(t, []string{"/cache"}, c.WritableRoots, "the caller's slice is left alone")
	assert.ElementsMatch(t, []string{"PYTHONDONTWRITEBYTECODE=1", "TMPDIR=/scratch"}, c.Env())

	noScratch := &Checks{WritableRoots: []string{"/cache"}}
	assert.Equal(t, []string{"/cache"}, noScratch.Writable())
	assert.Equal(t, []string{"PYTHONDONTWRITEBYTECODE=1"}, noScratch.Env(), "an empty TMPDIR would be the system's")
}
