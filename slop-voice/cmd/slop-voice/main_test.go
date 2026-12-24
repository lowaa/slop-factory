package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRun(t *testing.T) {
	assert.Zero(t, run([]string{"--help"}))
	assert.Equal(t, 1, run([]string{"serve", "--config", filepath.Join(t.TempDir(), "none")}))
}

// writers are how Go code puts something on disk. ParseMultipartForm and
// its relations do it without saying so, for a large upload.
var writers = map[string]bool{
	"os.Create": true, "os.CreateTemp": true, "os.OpenFile": true, "os.WriteFile": true, "os.Mkdir": true, "os.MkdirAll": true,
	"os.MkdirTemp": true, "os.OpenRoot": true, "os.OpenInRoot": true,
	".ParseMultipartForm": true, ".FormFile": true, ".FormValue": true, ".PostFormValue": true, ".ReadForm": true,
}

// mayWrite are the packages that put something on disk: installed models,
// the directories of the control socket and of the engines' sockets, and pi's configuration. None handles audio or text,
// which TestTheWritersHandleNoContent holds them to.
var mayWrite = []string{"models", "control", "socketdir", "pihome"}

// Slop Voice keeps nothing of a conversation, so nothing else writes files.
func TestNoContentIsEverWritten(t *testing.T) {
	t.Parallel()
	files := 0
	require.NoError(t, filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		files++
		pkg := filepath.Base(filepath.Dir(path))
		if strings.HasSuffix(pkg, "test") || slices.Contains(mayWrite, pkg) {
			return nil // the first are only for tests
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok {
				pkg, _ := s.X.(*ast.Ident)
				named := pkg != nil && writers[pkg.Name+"."+s.Sel.Name]
				assert.False(t, named || writers["."+s.Sel.Name], "%s: %s", set.Position(s.Pos()), s.Sel.Name)
			}
			return true
		})
		return nil
	}))
	assert.Greater(t, files, 10)
}

func TestTheWritersHandleNoContent(t *testing.T) {
	t.Parallel()
	for _, pkg := range mayWrite {
		files, err := filepath.Glob(filepath.Join("../../internal", pkg, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files)
		for _, path := range files {
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			require.NoError(t, err)
			for _, i := range f.Imports {
				assert.NotRegexp(t, `internal/(content|session)"$`, i.Path.Value, path)
			}
		}
	}
}
