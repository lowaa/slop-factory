#!/usr/bin/env bash
# Runs the harness module's lint and Go tests: what CI runs. Extra arguments
# go to `go test`. GOWORK=off tests it against its own go.mod, as a library
# several apps import, rather than against whatever versions the repo
# workspace pulls in.
# The race detector sleeps a second at every process exit by default; the
# suite re-runs its own test binary as fake harnesses, so each pays it.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../dev-tools/test_lib.sh"
test_go "${here}" gowork=off gorace=atexit_sleep_ms=0 -- "$@"
