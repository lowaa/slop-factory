package logx

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLevel(t *testing.T) {
	t.Parallel()
	none := func(string) (string, bool) { return "", false }
	env := func(v string) func(string) (string, bool) {
		return func(k string) (string, bool) { return v, k == LevelEnv }
	}
	l, err := Level("warn", none)
	require.NoError(t, err)
	assert.Equal(t, slog.LevelWarn, l)
	l, err = Level("warn", env("DEBUG"))
	require.NoError(t, err)
	assert.Equal(t, slog.LevelDebug, l, "the environment overrides the config")
	l, err = Level("", none)
	require.NoError(t, err)
	assert.Equal(t, slog.LevelInfo, l)
	_, err = Level("info", env("loud"))
	assert.ErrorContains(t, err, "SLOP_BOT_LOG")
}

// logMethods are slog's: the message comes first, or after a context.
var logMethods = map[string]int{
	"Debug": 0, "Info": 0, "Warn": 0, "Error": 0,
	"DebugContext": 1, "InfoContext": 1, "WarnContext": 1, "ErrorContext": 1,
}

// attrFuncs build one attribute from a key.
var attrFuncs = map[string]bool{"Any": true, "String": true, "Int": true, "Int64": true, "Bool": true, "Duration": true, "Time": true, "Group": true}

// Every key a slog call in the module logs under is one of Fields.
func TestLogFieldsAreRegistered(t *testing.T) {
	t.Parallel()
	var bad []string
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		bad = append(bad, unregisteredKeys(t, path)...)
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, bad, "log under a field name in logx.Fields (add a new one there)")
}

func unregisteredKeys(t *testing.T, path string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	require.NoError(t, err)
	var bad []string
	check := func(e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		key, err := strconv.Unquote(lit.Value)
		if err == nil && !slices.Contains(Fields, key) {
			bad = append(bad, fset.Position(lit.Pos()).String()+": "+key)
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "slog" && attrFuncs[sel.Sel.Name] && len(call.Args) > 0 {
			check(call.Args[0])
			return true
		}
		msgAt, ok := logMethods[sel.Sel.Name]
		if !ok || len(call.Args) <= msgAt {
			return true
		}
		if lit, ok := call.Args[msgAt].(*ast.BasicLit); !ok || lit.Kind != token.STRING {
			return true // not a log call's message
		}
		for i := msgAt + 1; i < len(call.Args); i += 2 {
			check(call.Args[i])
		}
		return true
	})
	return bad
}
