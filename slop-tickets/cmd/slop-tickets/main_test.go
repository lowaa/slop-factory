package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTheExitCodeSaysWhetherItWorked(t *testing.T) {
	t.Parallel()
	assert.Zero(t, run([]string{"--help"}))
	assert.Equal(t, 1, run([]string{"serve", "--listen", "0.0.0.0:0", "--db", t.TempDir() + "/tickets.db"}))
}
