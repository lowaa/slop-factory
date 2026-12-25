#!/usr/bin/env bash
# Runs the run-report contract's tests: plain Go, no Docker. It builds with
# GOWORK=off against its own go.mod, not the repo's root go.work: it depends
# only on released modules.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${here}"
# shellcheck source=SCRIPTDIR/../../dev-tools/test_lib.sh
. ../../dev-tools/test_lib.sh
test_go "${here}" gowork=off -- "$@"
