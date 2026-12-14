package testsupport_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/dev-tools/quality/internal/testmod"
	"github.com/lowaa/slop-factory/dev-tools/quality/internal/testsupport"
)

// scratch is a module with a main, the production code it reaches, and
// each kind of code no main reaches: some only its own package's tests
// reach, some other packages' tests do.
var scratch = map[string]string{
	"cmd/app/main.go": `package main

import (
	"example.com/scratch/lib"
	"example.com/scratch/other"
)

func main() {
	lib.Used()
	other.Run()
	_ = lib.NewServer()
}
`,
	"lib/lib.go": `package lib

func Used() {}

// Hook is exported for other packages' tests.
func Hook() {}

// OwnOnly is unwired: only lib's own tests call it.
func OwnOnly() {}

// XOwnOnly is unwired too: only lib's external test calls it.
func XOwnOnly() {}

func Map[T any](v T) T { return v }

type Box[T any] struct{ v T }

func (b *Box[T]) Get() T { return b.v }

type Server struct{ routes []string }

func NewServer() *Server { return &Server{} }

func (s *Server) Routes() []string { return s.routes }
`,
	"lib/lib_test.go": `package lib

import "testing"

func TestOwn(t *testing.T) { OwnOnly() }
`,
	"lib/x_test.go": `package lib_test

import (
	"testing"

	"example.com/scratch/lib"
	"example.com/scratch/libtest"
)

func TestX(t *testing.T) {
	lib.XOwnOnly()
	libtest.Fake()
}
`,
	"root.go": `package scratch

// Root is for other packages' tests, in the module's root package.
func Root() {}
`,
	"libtest/libtest.go": `package libtest

func Fake() {}
`,
	"other/other.go": `package other

func Run() {}

// Helper is exported for third's tests.
func Helper() {}
`,
	"other/other_test.go": `package other

import (
	"testing"

	"example.com/scratch"
	"example.com/scratch/lib"
	"example.com/scratch/libtest"
)

func TestOther(t *testing.T) {
	scratch.Root()
	lib.Hook()
	libtest.Fake()
	_ = lib.Map(1)
	_ = (&lib.Box[int]{}).Get()
	_ = lib.NewServer().Routes()
}
`,
	"third/third.go": `package third
`,
	"third/third_test.go": `package third

import (
	"testing"

	"example.com/scratch/other"
)

func TestThird(t *testing.T) { other.Helper() }
`,
	"unwired/unwired.go": `package unwired

func Waiting() {}
`,
	"unwired/unwired_test.go": `package unwired

import "testing"

func TestWaiting(t *testing.T) { Waiting() }
`,
	"onlytests/only_test.go": `package onlytests

import "testing"

func TestOnly(t *testing.T) {}
`,
}

func TestFindListsWhatOnlyOtherPackagesTestsReach(t *testing.T) {
	t.Parallel()
	f := &testsupport.Finder{Dir: testmod.Write(t, scratch), Env: append(os.Environ(), "GOWORK=off")}

	got, err := f.Find()

	require.NoError(t, err)
	// Not OwnOnly, XOwnOnly, or the unwired and third packages: only their
	// own tests reach them, so they're waiting to be wired.
	assert.Equal(t, []string{
		"./ package",
		"lib/lib.go Box.Get",
		"lib/lib.go Hook",
		"lib/lib.go Map",
		"lib/lib.go Server.Routes",
		"libtest/ package",
		"libtest/libtest.go Fake",
		"onlytests/ package",
		"other/other.go Helper",
		"root.go Root",
	}, got)
}

func TestFindWithNoTestsFindsNothing(t *testing.T) {
	t.Parallel()
	dir := testmod.Write(t, map[string]string{
		"cmd/app/main.go": "package main\n\nfunc main() {}\n",
		"lib/lib.go":      "package lib\n\nfunc Unwired() {}\n",
	})
	got, err := (&testsupport.Finder{Dir: dir, Env: append(os.Environ(), "GOWORK=off")}).Find()
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestFindNeedsAMain(t *testing.T) {
	t.Parallel()
	dir := testmod.Write(t, map[string]string{"lib/lib.go": "package lib\n"})
	_, err := (&testsupport.Finder{Dir: dir, Env: append(os.Environ(), "GOWORK=off")}).Find()
	assert.ErrorContains(t, err, "no main packages")
}

func TestFindFailsOnABrokenPackage(t *testing.T) {
	t.Parallel()
	dir := testmod.Write(t, map[string]string{"cmd/app/main.go": "package main\n\nfunc main() { undefined() }\n"})
	_, err := (&testsupport.Finder{Dir: dir, Env: append(os.Environ(), "GOWORK=off")}).Find()
	assert.ErrorContains(t, err, "contain errors")
}
