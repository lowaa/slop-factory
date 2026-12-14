// Package testsupport finds a Go module's test-support code: what no main
// reaches but another package's tests do. deadcode reports it as
// unreachable, yet it isn't waiting to be wired: fakes, *test packages,
// conformance suites and the hooks a production type exports for other
// packages' tests. dev-tools/lint/go.sh drops it from deadcode's findings,
// so the allow-list only holds code that is.
//
// A package's own tests don't count: code that only they reach is
// unwired, not test support.
package testsupport

import (
	"errors"
	"fmt"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/callgraph/rta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// Finder loads one module, its tests included, and classifies its code.
type Finder struct {
	// Dir is the module's root directory.
	Dir string
	// Env is the go command's environment; nil is the process's.
	Env []string
}

// Finding is one line of the result, in go.sh's deadcode format:
// "<file> <symbol>" for a function or method, "<dir>/ package" for a
// package, paths relative to the module.
type Finding = string

// program is the loaded module: the SSA program and what the analysis
// needs of go/packages, which ssautil doesn't keep.
type program struct {
	dir   string
	fset  *token.FileSet
	mains []*ssa.Function
	tests []*testBinary
	pkgs  []*packages.Package
}

// testBinary is P.test: its roots, and the package P it tests.
type testBinary struct {
	under string
	roots []*ssa.Function
	pkg   *packages.Package
}

// Find lists the module's test-support functions and packages, sorted.
func (f *Finder) Find() ([]Finding, error) {
	p, err := f.load()
	if err != nil {
		return nil, err
	}
	live := p.reached(p.mains)
	livePkgs := p.mainDeps()
	var tests []*testBinary
	var out []Finding
	for _, t := range p.tests {
		deps := p.otherModuleDeps(t)
		if len(deps) == 0 {
			continue // it can reach none of the module's code but its own
		}
		tests = append(tests, t)
		for _, dep := range deps {
			if line, ok := p.packageLine(dep); ok && !livePkgs[dep.PkgPath] {
				out = append(out, line)
			}
		}
	}
	out = append(out, p.testSupportFuncs(tests, live)...)
	out = append(out, p.testOnlyPackages(livePkgs)...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (f *Finder) load() (*program, error) {
	dir, err := filepath.Abs(f.Dir)
	if err != nil {
		return nil, err
	}
	cfg := &packages.Config{
		Mode:  packages.LoadAllSyntax | packages.NeedModule | packages.NeedForTest,
		Tests: true,
		Dir:   dir,
		Env:   f.Env,
	}
	initial, err := packages.Load(cfg, "./...")
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", dir, err)
	}
	if packages.PrintErrors(initial) > 0 {
		return nil, errors.New("the module's packages contain errors")
	}
	prog, ssaPkgs := ssautil.AllPackages(initial, ssa.InstantiateGenerics)
	prog.Build()
	// The SSA program is all the analysis needs of the syntax and type
	// information, the bulk of the memory; free it.
	packages.Visit(initial, nil, func(pkg *packages.Package) { pkg.Syntax, pkg.TypesInfo = nil, nil })
	p := &program{dir: dir, fset: prog.Fset, pkgs: initial}
	for i, pkg := range initial {
		sp := ssaPkgs[i]
		if sp == nil || pkg.Name != "main" {
			continue
		}
		roots := []*ssa.Function{sp.Func("init"), sp.Func("main")}
		if under, ok := strings.CutSuffix(pkg.PkgPath, ".test"); ok && pkg.ID == pkg.PkgPath {
			p.tests = append(p.tests, &testBinary{under: under, roots: roots, pkg: pkg})
		} else if pkg.ForTest == "" {
			p.mains = append(p.mains, roots...)
		}
	}
	if len(p.mains) == 0 {
		return nil, fmt.Errorf("%s: no main packages", dir)
	}
	return p, nil
}

// reached is the source positions RTA reaches from roots. Positions, not
// functions: a package compiled for a test binary is a distinct SSA
// package, so one declaration has several functions (deadcode does the
// same).
func (p *program) reached(roots []*ssa.Function) map[token.Position]bool {
	out := map[token.Position]bool{}
	for fn := range rta.Analyze(roots, false).Reachable {
		if fn.Pos().IsValid() {
			out[p.fset.Position(fn.Pos())] = true
		}
	}
	return out
}

// testSupportFuncs: the top-level functions that no main reaches, but a
// test binary of another package does.
//
// One call graph over every binary would be wrong: they share package
// testing, whose dynamic calls would reach every binary's tests, so a
// package's own tests would count. An RTA per binary is right but slow (a
// second or so each, for a hundred binaries). So the binaries are grouped
// by each bit of their index, a group per bit and value: any two binaries
// differ in some bit, so for each package some group holds each other
// binary and never its own. 2·log2(n) analyses rather than n.
func (p *program) testSupportFuncs(tests []*testBinary, live map[token.Position]bool) []Finding {
	owner := map[string]int{}
	for i, t := range tests {
		owner[t.under], owner[t.under+"_test"] = i, i
	}
	var groups []group
	for bit := 0; bit == 0 || 1<<bit < len(tests); bit++ {
		groups = append(groups, group{bit, 0}, group{bit, 1})
	}
	// The analyses are independent, and the program is safe to share once
	// built (ssa locks what RTA creates on demand).
	found := make([][]Finding, len(groups))
	var wg sync.WaitGroup
	for gi, g := range groups {
		wg.Go(func() { found[gi] = p.groupFuncs(tests, owner, g, live) })
	}
	wg.Wait()
	return slices.Concat(found...)
}

// group is the test binaries whose index has the given value at bit.
type group struct{ bit, side int }

func (g group) has(i int) bool { return (i>>g.bit)&1 == g.side }

// groupFuncs: what g's binaries reach, of the module's top-level functions
// no main reaches, but for those whose own package's binary is in g.
func (p *program) groupFuncs(tests []*testBinary, owner map[string]int, g group, live map[token.Position]bool) []Finding {
	var roots []*ssa.Function
	for i, t := range tests {
		if g.has(i) {
			roots = append(roots, t.roots...)
		}
	}
	if len(roots) == 0 {
		return nil
	}
	var out []Finding
	for fn := range rta.Analyze(roots, false).Reachable {
		fn = topLevel(fn)
		if fn == nil {
			continue
		}
		if i, ok := owner[fn.Pkg.Pkg.Path()]; ok && g.has(i) {
			continue // its own package's tests are in this group
		}
		posn := p.fset.Position(fn.Pos())
		if rel, ok := p.rel(posn.Filename); ok && !live[posn] {
			out = append(out, rel+" "+name(fn))
		}
	}
	return out
}

// topLevel is fn's source declaration, nil for a function deadcode doesn't
// report: a closure or a synthetic wrapper.
func topLevel(fn *ssa.Function) *ssa.Function {
	if fn.Origin() != nil {
		fn = fn.Origin()
	}
	if fn.Parent() != nil || fn.Synthetic != "" || fn.Pkg == nil || !fn.Pos().IsValid() {
		return nil
	}
	return fn
}

// otherModuleDeps: the module's packages test binary t imports, but for
// the one it tests.
func (p *program) otherModuleDeps(t *testBinary) []*packages.Package {
	var out []*packages.Package
	packages.Visit([]*packages.Package{t.pkg}, nil, func(dep *packages.Package) {
		if dep == t.pkg || dep.PkgPath == t.under || dep.PkgPath == t.under+"_test" {
			return
		}
		if _, ok := p.packageLine(dep); ok {
			out = append(out, dep)
		}
	})
	return out
}

// testOnlyPackages: packages with no file but tests, which nothing can
// import.
func (p *program) testOnlyPackages(live map[string]bool) []Finding {
	var out []Finding
	for _, pkg := range p.pkgs {
		if pkg.ForTest != "" || pkg.Name == "main" || len(pkg.GoFiles) > 0 || live[pkg.PkgPath] {
			continue
		}
		if line, ok := p.packageLine(pkg); ok {
			out = append(out, line)
		}
	}
	return out
}

// mainDeps is every package path a main imports, the mains included.
func (p *program) mainDeps() map[string]bool {
	live := map[string]bool{}
	var mains []*packages.Package
	for _, pkg := range p.pkgs {
		if pkg.Name == "main" && pkg.ForTest == "" && !strings.HasSuffix(pkg.PkgPath, ".test") {
			mains = append(mains, pkg)
		}
	}
	packages.Visit(mains, nil, func(dep *packages.Package) { live[dep.PkgPath] = true })
	return live
}

// packageLine is "<dir>/ package" for one of the module's packages, false
// for another module's. A package with only tests has no files of its own,
// so its directory is its test variants'.
func (p *program) packageLine(pkg *packages.Package) (Finding, bool) {
	file := p.anyFile(pkg)
	if file == "" {
		return "", false
	}
	rel, ok := p.rel(filepath.Dir(file))
	if !ok {
		return "", false
	}
	if rel == "." {
		return "./ package", true
	}
	return rel + "/ package", true
}

func (p *program) anyFile(pkg *packages.Package) string {
	if len(pkg.GoFiles) > 0 {
		return pkg.GoFiles[0]
	}
	for _, v := range p.pkgs {
		if v.ForTest == pkg.PkgPath && len(v.GoFiles) > 0 {
			return v.GoFiles[0]
		}
	}
	return ""
}

// rel is a path relative to the module, false for one outside it.
func (p *program) rel(path string) (string, bool) {
	rel, err := filepath.Rel(p.dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// name is deadcode's name for a top-level function: "F", or "T.M" for a
// method, the receiver's pointer and type arguments dropped.
func name(fn *ssa.Function) string {
	obj, ok := fn.Object().(*types.Func)
	if !ok {
		return fn.Name()
	}
	recv := obj.Signature().Recv()
	if recv == nil {
		return obj.Name()
	}
	t := recv.Type()
	if ptr, isPtr := types.Unalias(t).(*types.Pointer); isPtr {
		t = ptr.Elem()
	}
	if named, isNamed := types.Unalias(t).(*types.Named); isNamed {
		return named.Obj().Name() + "." + obj.Name()
	}
	return obj.Name()
}
