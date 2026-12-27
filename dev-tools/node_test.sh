#!/usr/bin/env bash
# node --test for the TypeScript suites, refusing a name that is no file:
# node runs the files it finds and ignores the rest, so a misspelt suite
# would pass by never running.
#
#   node_test.sh [--OPTION[=VALUE]...] FILE...
#
# An option's value is attached with =, as a separate one looks like a file.
set -euo pipefail

files=0
for arg in "$@"; do
  [[ "${arg}" != -* ]] || continue
  [[ -f "${arg}" ]] || {
    echo "node_test.sh: ${arg}: no such test file (an option's value is attached: --option=value)" >&2
    exit 2
  }
  files=$((files + 1))
done
((files)) || {
  echo "node_test.sh: no test file given" >&2
  exit 2
}
exec node --experimental-strip-types --test "$@"
