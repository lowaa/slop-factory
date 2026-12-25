#!/usr/bin/env bash
# Runs slop-voice's lint and Go tests: what CI runs. Extra arguments go to
# `go test`.
# CI runs the suite once, in quality.sh straight after this: the same -race
# run, with coverage on; SKIP_GO_TESTS=1 leaves test.sh its lint.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../dev-tools/test_lib.sh"
test_go "${here}" skip=SKIP_GO_TESTS -- "$@"

# The linters (dev-tools/lint/README.md), on the host.
"${here}/../dev-tools/lint/ruff.sh" "${here}"
