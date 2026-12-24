#!/usr/bin/env bash
# Runs slop-voice's lint and Go tests: what CI runs. Extra arguments go to
# `go test`.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

# The linters (dev-tools/lint/README.md), on the host.
../dev-tools/lint/go.sh .
../dev-tools/lint/ruff.sh .

unformatted="$(gofmt -l .)"
if [[ -n ${unformatted} ]]; then
  echo "gofmt needed:" >&2
  echo "${unformatted}" >&2
  exit 1
fi
go vet ./...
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
