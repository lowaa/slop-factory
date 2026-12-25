#!/usr/bin/env bash
# Runs the quality tool's lint, Go tests and shellspec suite: what CI runs.
# Extra arguments go to `go test`, e.g. `./test.sh -run TestCompare ./internal/coverage`.
# GOWORK=off: the tool is tested as quality_lib.sh builds it, against its
# own go.sum.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../test_lib.sh"
test_go "${here}" gowork=off -- "$@"

command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec
