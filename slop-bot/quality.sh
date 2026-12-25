#!/usr/bin/env bash
# Coverage, complexity and test time against quality_baseline/; see
# dev-tools/quality/README.md for the flags. A plain run also checks the
# control API's schema (webapi/check.sh).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
. "$(git -C "${here}" rev-parse --show-toplevel)/dev-tools/quality/quality_lib.sh"
if (($# == 0)); then
  "${here}/webapi/check.sh"
fi
# shellcheck source=SCRIPTDIR/race_env.sh
. "${here}/race_env.sh"
quality_go "${here}" "$@"
