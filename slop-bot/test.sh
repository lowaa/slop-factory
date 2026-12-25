#!/usr/bin/env bash
# Runs slop-bot's lint and Go tests: what CI runs. Extra arguments go to
# `go test`, e.g. `./test.sh -run TestScheduler ./internal/agents`.
# It builds in the repo's go.work, as the repo's other apps do: sibling
# modules resolve there, not through tagged releases.
# CI runs the suite once, in quality.sh straight after this: the same -race
# run, with coverage on; SKIP_GO_TESTS=1 leaves test.sh its lint.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${here}"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. ../dev-tools/test_lib.sh
# race_env.sh sets GORACE and the SQLite -race=false GOFLAGS; the suite's
# tests build slop-tickets themselves, so export it before the Go suite.
# shellcheck source=SCRIPTDIR/race_env.sh
. ./race_env.sh
test_go "${here}" skip=SKIP_GO_TESTS -- "$@"

# dev.sh's specs.
command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec
# The tests run it as their ticket server: fail here if it doesn't build.
# The literal ../slop-tickets is what dev-tools/ci/affected.sh follows.
go -C ../slop-tickets build -o /dev/null ./cmd/slop-tickets
