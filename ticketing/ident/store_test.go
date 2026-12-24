package ident_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/ticketing/ident"
)

func TestCheckStoreID(t *testing.T) {
	t.Parallel()
	for _, ok := range []ident.StoreID{"s0a1b2c3d4e", "g9f8e7d6c5b", "abcdef", "z23456789012345678901234"} {
		assert.NoError(t, ident.CheckStoreID(ok), ok)
	}
	// 't' first would read as a ticket (slop-bot/t3/...), and the rest
	// would break a ref or a directory name.
	for _, bad := range []ident.StoreID{"", "t0a1b2c3d4e", "S0a1b2c3d4e", "0abcdef", "abcde", "s0a1-b2c3", "s0a1/b2c3", "a234567890123456789012345"} {
		assert.ErrorIs(t, ident.CheckStoreID(bad), ident.ErrInvalidID, bad)
	}
}
