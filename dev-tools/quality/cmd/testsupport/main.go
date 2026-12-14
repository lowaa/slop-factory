// Command testsupport prints a Go module's test-support code, one line
// each, in dev-tools/lint/go.sh's deadcode format: what no main reaches but
// another package's tests do. go.sh drops these lines from deadcode's
// findings. See internal/testsupport.
//
//	testsupport [MODULE_DIR]
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/lowaa/slop-factory/dev-tools/quality/internal/testsupport"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errOut io.Writer) int {
	if len(args) > 1 {
		_, _ = fmt.Fprintln(errOut, "usage: testsupport [MODULE_DIR]")
		return 2
	}
	f := &testsupport.Finder{Dir: "."}
	if len(args) == 1 {
		f.Dir = args[0]
	}
	lines, err := f.Find()
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "testsupport:", err)
		return 1
	}
	for _, l := range lines {
		_, _ = fmt.Fprintln(out, l)
	}
	return 0
}
