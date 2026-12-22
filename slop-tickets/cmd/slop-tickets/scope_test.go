package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	repo = "github.com/lowaa/slop-factory/"
	// budget is the server's size in lines of Go: hand-written, tests apart.
	// It is meant to stay small enough to read in a sitting. Going over it is
	// the user's decision, asked for on a ticket, not a number to raise.
	budget = 5000
)

// counted is what the budget covers: this module, and what ticketing has
// only for it. The store isn't, as it is slop-bot's too.
var counted = []string{"../..", "../../../ticketing/api", "../../../ticketing/client"}

// allowed is every package of this repo in the server. A new one is a new
// responsibility: see "It never" in README.md before adding it.
var allowed = []string{
	"slop-tickets/cmd/slop-tickets",
	"slop-tickets/internal/cli",
	"slop-tickets/internal/server",
	"ticketing/api",
	"ticketing/api/gen/sloptickets/v1",
	"ticketing/api/gen/sloptickets/v1/slopticketsv1connect",
	"ticketing/ident",
	"ticketing/local",
	"ticketing/sqlitex",
	"ticketing/tickets",
}

func TestTheServerStaysSmall(t *testing.T) {
	t.Parallel()
	lines := 0
	for _, dir := range counted {
		require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			files := token.NewFileSet()
			f, err := parser.ParseFile(files, path, nil, parser.ParseComments)
			if err == nil && !ast.IsGenerated(f) {
				lines += files.File(f.FileStart).LineCount()
			}
			return err
		}))
	}
	require.NotZero(t, lines)
	assert.LessOrEqual(t, lines, budget, "the server is over its budget: ask on the ticket")
	t.Logf("%d of %d lines", lines, budget)
}

func TestTheServerHasOnlyItsOwnPackages(t *testing.T) {
	t.Parallel()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", repo+"slop-tickets/...").Output()
	require.NoError(t, err)
	var got []string
	for p := range strings.FieldsSeq(string(out)) {
		if own, ok := strings.CutPrefix(p, repo); ok {
			assert.False(t, strings.HasPrefix(own, "slop-bot"), "the server never imports slop-bot: %s", own)
			got = append(got, own)
		}
	}
	slices.Sort(got)
	assert.Equal(t, allowed, got)
}
