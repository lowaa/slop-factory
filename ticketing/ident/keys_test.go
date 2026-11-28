package ident

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckTicketID(t *testing.T) {
	t.Parallel()
	for _, ok := range []TicketID{"42", "PROJ-123", "0193a2b4-7c1d-7e2f-9a3b-4c5d6e7f8091", "acme:PROJ-1", "a.b_c~d",
		TicketID(strings.Repeat("a", MaxTicketIDLen))} {
		assert.NoError(t, CheckTicketID(ok), "%q", ok)
	}
	for _, bad := range []TicketID{"", "a b", "a/b", "a\x00", "ü", TicketID(strings.Repeat("a", MaxTicketIDLen+1)),
		TicketID(strings.Repeat("A", MaxPathSafeLen/3+1))} {
		assert.ErrorIs(t, CheckTicketID(bad), ErrInvalidID, "%q", bad)
	}
}

func TestNamespace(t *testing.T) {
	t.Parallel()
	require.NoError(t, CheckNamespace(""))
	require.NoError(t, CheckNamespace("st-acme"))
	for _, bad := range []Namespace{"Acme", "a:b", "-a", "a-", "a--b", Namespace(strings.Repeat("a", MaxNamespaceLen+1))} {
		assert.ErrorIs(t, CheckNamespace(bad), ErrInvalidID, "%q", bad)
	}

	var local Namespace
	assert.Equal(t, TicketID("42"), local.Qualify("42"), "the default namespace's ids stand as they are")
	native, ok := local.Native("42")
	assert.True(t, ok)
	assert.Equal(t, TicketID("42"), native)
	_, ok = local.Native("st-acme:42")
	assert.False(t, ok, "a qualified id is another namespace's")

	ns := Namespace("st-acme")
	assert.Equal(t, TicketID("st-acme:PROJ-1"), ns.Qualify("PROJ-1"))
	native, ok = ns.Native("st-acme:PROJ-1")
	assert.True(t, ok)
	assert.Equal(t, TicketID("PROJ-1"), native)
	for _, other := range []TicketID{"PROJ-1", "st-other:PROJ-1", "st-acme:", "st-acmex:1"} {
		_, ok = ns.Native(other)
		assert.False(t, ok, "%q", other)
	}
}

func TestPathSafe(t *testing.T) {
	t.Parallel()
	for id, want := range map[TicketID]string{
		"42":          "42",
		"abc9":        "abc9",
		"PROJ-123":    "_50_52_4f_4a_2d123",
		"st-acme:7":   "st_2dacme_3a7",
		"a_b":         "a_5fb",
		"0193a2b4-7c": "0193a2b4_2d7c",
	} {
		assert.Equal(t, want, PathSafe(id), "%q", id)
		back, err := ParsePathSafe(want)
		require.NoError(t, err)
		assert.Equal(t, id, back)
	}
	// Ids that differ only in case stay apart on a case-folding filesystem.
	assert.NotEqual(t, strings.ToLower(PathSafe("Proj")), strings.ToLower(PathSafe("proj")))
	for _, bad := range []string{"", "A", "a-b", "_", "_4", "_zz", "_4A", "_61", "a_2"} {
		_, err := ParsePathSafe(bad)
		assert.ErrorIs(t, err, ErrInvalidID, "%q", bad)
	}
}
