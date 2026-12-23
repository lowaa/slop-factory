#!/usr/bin/env bash
# Runs the harness module's lint and Go tests: what CI runs. Extra arguments
# go to `go test`. GOWORK=off tests it against its own go.mod, as a library
# several apps import, rather than against whatever versions the repo
# workspace pulls in.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

# The linters (dev-tools/lint/README.md), on the host.
../dev-tools/lint/go.sh .

unformatted="$(gofmt -l .)"
if [[ -n ${unformatted} ]]; then
  echo "gofmt needed:" >&2
  echo "${unformatted}" >&2
  exit 1
fi
export GOWORK=off
go vet ./...
# The race detector sleeps a second at every process exit by default; the
# suite re-runs its own test binary as fake harnesses, so each pays it.
export GORACE="${GORACE:-atexit_sleep_ms=0}"
if (($#)); then
  go test -race "$@"
else
  go test -race ./...
fi
