package gremlins

import (
	"cmp"
	"fmt"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Share is one of Of parts a package's mutants are split into, counted from
// 1, so that several machines can measure the package between them.
type Share struct {
	Index int
	Of    int
}

// ParseShare reads "I/N".
func ParseShare(s string) (Share, error) {
	var sh Share
	if n, err := fmt.Sscanf(s, "%d/%d", &sh.Index, &sh.Of); err != nil || n != 2 || sh.String() != s ||
		sh.Index < 1 || sh.Index > sh.Of {
		return Share{}, fmt.Errorf("share %q: want I/N, I from 1 to N", s)
	}
	return sh, nil
}

func (s Share) String() string { return fmt.Sprintf("%d/%d", s.Index, s.Of) }

// Excludes is the --exclude-files pattern that leaves gremlins this share of
// the files directly in dir: it names the files of the other shares, and is
// empty when they have none. Naming those, not this share's own, means a file
// the split doesn't know of is measured by every share, which Join refuses,
// rather than by none.
func (s Share) Excludes(dir string) (string, error) {
	files, err := sources(dir)
	if err != nil {
		return "", err
	}
	var others []string
	for i, names := range split(files, s.Of) {
		if i != s.Index-1 {
			for _, n := range names {
				others = append(others, regexp.QuoteMeta(n))
			}
		}
	}
	if len(others) == 0 {
		return "", nil
	}
	slices.Sort(others)
	return "^(" + strings.Join(others, "|") + ")$", nil
}

// source is a file and about how many mutants it has.
type source struct {
	name    string
	mutants int
}

func sources(dir string) ([]source, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var out []source
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		data, err := os.ReadFile(p) // #nosec G304 -- a source file of the package being measured
		if err != nil {
			return nil, err
		}
		out = append(out, source{name: filepath.Base(p), mutants: operators(data)})
	}
	return out, nil
}

// split deals the files to n shares, the largest first, each to the share
// with the least so far. The order is total, so every machine deals alike.
func split(files []source, n int) [][]string {
	slices.SortFunc(files, func(a, b source) int {
		return cmp.Or(cmp.Compare(b.mutants, a.mutants), cmp.Compare(a.name, b.name))
	})
	shares, load := make([][]string, n), make([]int, n)
	for _, f := range files {
		least := slices.Index(load, slices.Min(load))
		shares[least] = append(shares[least], f.name)
		load[least] += f.mutants
	}
	return shares
}

// operators counts the mutants src's tokens make with the mutators mutation.sh
// turns on. It only weighs files against each other: gremlins decides what is
// a mutant. Multiplication is left out, as nearly every * is a pointer's.
func operators(src []byte) int {
	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, func(token.Position, string) {}, 0)
	n := 0
	for {
		switch _, tok, _ := s.Scan(); tok {
		case token.EOF:
			return n
		case token.EQL, token.NEQ, token.LAND, token.LOR,
			token.ADD, token.SUB, token.QUO, token.REM, token.INC, token.DEC:
			n++
		case token.LSS, token.GTR, token.LEQ, token.GEQ, // a boundary and a negation
			token.ADD_ASSIGN, token.SUB_ASSIGN, token.MUL_ASSIGN, token.QUO_ASSIGN, token.REM_ASSIGN,
			token.AND_ASSIGN, token.OR_ASSIGN, token.XOR_ASSIGN, token.AND_NOT_ASSIGN,
			token.SHL_ASSIGN, token.SHR_ASSIGN: // inverted, and made a plain =
			n += 2
		}
	}
}

// Join is the report of a package measured in shares. A file two of them
// measured is an error: its mutants would count twice.
func Join(reports []*Report) (*Report, error) {
	out := &Report{SchemaVersion: schemaVersion}
	seen := map[string]bool{}
	for _, r := range reports {
		for _, f := range r.Files {
			if seen[f.Name] {
				return nil, fmt.Errorf("%s is in more than one share", f.Name)
			}
			seen[f.Name] = true
			out.Files = append(out.Files, f)
		}
	}
	return out, nil
}
