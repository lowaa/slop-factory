#!/usr/bin/env bash
# Runs the reviewer's Go tests and lint (what CI runs). Plain Go with no
# Docker: it builds in the repo's root go.work, because it depends
# on slop-review/report, which is not a tagged release.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../dev-tools/test_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../dev-tools/test_lib.sh"
test_go "${here}" -- "$@"

# review.sh itself, with go stubbed.
"$(git rev-parse --show-toplevel)/bats/run.sh" review.bats
command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec
