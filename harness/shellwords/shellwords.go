// Package shellwords quotes argv as bash reads it back, for the places
// slop-bot turns a command into one shell line: a hook's command, and an
// argv a harness reports for the merge guard to classify.
package shellwords

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Join is argv as the shell line that runs it, quoted so that each argument
// is read as the one word it is: `["bash","-lc","gh pr merge 1"]` is read
// as the shell it starts. An argument bash can't quote (a NUL) is left as
// it is: this is for reading a command, not running one.
func Join(argv []string) string {
	quoted := make([]string, 0, len(argv))
	for _, a := range argv {
		q, err := syntax.Quote(a, syntax.LangBash)
		if err != nil {
			q = a
		}
		quoted = append(quoted, q)
	}
	return strings.Join(quoted, " ")
}

// Command is argv quoted as a command line to run, failing on an argument
// bash can't quote rather than running something else.
func Command(argv []string) (string, error) {
	quoted := make([]string, 0, len(argv))
	for _, a := range argv {
		q, err := syntax.Quote(a, syntax.LangBash)
		if err != nil {
			return "", err
		}
		quoted = append(quoted, q)
	}
	return strings.Join(quoted, " "), nil
}
