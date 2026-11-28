#!/usr/bin/env bash
# Runs the ticketing module's lint and Go tests: what CI runs. Extra arguments
# go to `go test`. GOWORK=off tests it against its own go.mod, as a library
# slop-bot and slop-tickets both import, rather than against whatever versions
# the repo workspace pulls in.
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
if (($#)); then
  go test -race "$@"
else
  go test -race ./...
fi
