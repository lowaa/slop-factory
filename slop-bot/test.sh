#!/usr/bin/env bash
# Runs slop-bot's lint and Go tests: what CI runs. Extra arguments go to
# `go test`, e.g. `./test.sh -run TestScheduler ./internal/agents`.
# It builds in the repo's go.work, as the repo's other apps do: sibling
# modules resolve there, not through tagged releases.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

# The linters and the deadcode check (dev-tools/lint/README.md).
../dev-tools/lint/go.sh .

unformatted="$(gofmt -l .)"
if [[ -n ${unformatted} ]]; then
  echo "gofmt needed:" >&2
  echo "${unformatted}" >&2
  exit 1
fi
go vet ./...
# dev.sh's specs.
command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec
# Before the build below: the tests build slop-tickets again in this
# environment, and then find it cached.
# shellcheck source=SCRIPTDIR/race_env.sh
. ./race_env.sh
# The tests run it as their ticket server: say here if it doesn't build.
# Named by its root, which is what dev-tools/ci/affected.sh goes by.
go -C ../slop-tickets build -o /dev/null ./cmd/slop-tickets
# CI runs the suite once, in quality.sh straight after this: the same -race
# run, with coverage on.
if [[ "${SKIP_GO_TESTS:-}" == 1 ]]; then
  exit 0
fi
if (($#)); then
  go test -race "$@"
else
  go test -race ./...
fi
