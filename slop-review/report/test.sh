#!/usr/bin/env bash
# Runs the run-report contract's tests: plain Go, no Docker. It builds in
# the repo's root go.work, though it needs nothing from it: it depends only
# on released modules.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${here}"
# shellcheck source=SCRIPTDIR/../../dev-tools/test_lib.sh
. ../../dev-tools/test_lib.sh
test_go "${here}" -- "$@"
