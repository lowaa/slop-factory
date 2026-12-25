#!/usr/bin/env bash
# Runs the ticketing module's lint and Go tests: what CI runs. Extra arguments
# go to `go test`. GOWORK=off tests it against its own go.mod, as a library
# slop-bot and slop-tickets both import, rather than against whatever versions
# the repo workspace pulls in.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../dev-tools/test_lib.sh"
test_go "${here}" gowork=off -- "$@"
