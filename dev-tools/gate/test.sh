#!/usr/bin/env bash
# Runs gate's lint and Go tests: what CI runs.
# Extra arguments go to `go test`, e.g. `./test.sh -run TestDecide ./internal/queue`.
# GOWORK=off: the tool is tested as README.md installs it, against its own
# go.sum. Both platforms are vetted from either: nothing else here compiles
# the other's files.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../test_lib.sh"
test_go "${here}" gowork=off vet=linux,darwin -- "$@"
