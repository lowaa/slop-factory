#!/usr/bin/env bash
# Runs slop-bot's lint and Go tests: what CI runs. Extra arguments go to
# `go test`, e.g. `./test.sh -run TestScheduler ./internal/agents`.
# It builds in the repo's go.work, as the repo's other apps do: sibling
# modules resolve there, not through tagged releases.
# The race detector sleeps a second at every process exit by default; the
# suite re-runs its own test binary as fake agents and hooks, so each pays it.
# CI runs the suite once, in quality.sh straight after this: the same -race
# run, with coverage on; SKIP_GO_TESTS=1 leaves test.sh its lint.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../dev-tools/test_lib.sh"
test_go "${here}" gorace=atexit_sleep_ms=0 skip=SKIP_GO_TESTS -- "$@"

# dev.sh's specs.
command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec
# The tests run it as their ticket server: say here if it doesn't build.
# Named by its root, which is what dev-tools/ci/affected.sh goes by.
go -C "${here}/../slop-tickets" build -o /dev/null ./cmd/slop-tickets
