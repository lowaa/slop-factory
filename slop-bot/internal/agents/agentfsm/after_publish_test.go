package agentfsm

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Which effects wait for their step's status to be published is part of
// the machine's contract with its owner (AfterPublish). Every effect is
// listed, so a new one is classified on purpose.
func TestWhichEffectsRunAfterThePublish(t *testing.T) {
	t.Parallel()
	after := map[Effect]bool{
		Deliver{}: true, Steer{}: true, Nudge{}: true, Recover{}: true, KickScheduler{}: true, RunEnd{}: true,

		StartTimer{}: false, StopTimer{}: false, PumpConv{}: false, LoadSettleFacts{}: false,
		Interrupt{}: false, StopConv{}: false, Shutdown{}: false, Requeue{}: false,
		SyncWorktrees{}: false, Cleanup{}: false, RevokeMerge{}: false, HandOver{}: false,
		ReleaseLease{}: false, ResumeConv{}: false, Finish{}: false, Notify{}: false,
		TellUser{}: false, Record{}: false, QueueForSlot{}: false, Dequeue{}: false,
		Reply{}: false, Defer{}: false, ForgetTurn{}: false,
	}
	var listed []string
	for f, want := range after {
		listed = append(listed, fmt.Sprintf("%T", f)[len("agentfsm."):])
		_, got := f.(AfterPublish)
		assert.Equal(t, want, got, "%T", f)
	}
	assert.ElementsMatch(t, effectTypes(t), listed, "every effect is classified")
}

// effectTypes names the types with an effect method, from the source.
func effectTypes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	var names []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "effect" {
				continue
			}
			if id, ok := fn.Recv.List[0].Type.(*ast.Ident); ok && !slices.Contains(names, id.Name) {
				names = append(names, id.Name)
			}
		}
	}
	return names
}
