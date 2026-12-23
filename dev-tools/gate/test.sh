#!/usr/bin/env bash
# Runs gate's lint and Go tests: what CI runs.
# Extra arguments go to `go test`, e.g. `./test.sh -run TestDecide ./internal/queue`.
# GOWORK=off: the tool is tested as README.md installs it, against its own
# go.sum.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

# The linters (dev-tools/lint/README.md), on the host.
../../dev-tools/lint/go.sh .

export GOWORK=off
unformatted="$(gofmt -l .)"
if [[ -n ${unformatted} ]]; then
  echo "gofmt needed:" >&2
  echo "${unformatted}" >&2
  exit 1
fi
# Both platforms from either: nothing else here compiles the other's files.
GOOS=linux go vet ./...
GOOS=darwin go vet ./...
if (($#)); then
  go test -race "$@"
else
  go test -race ./...
fi
