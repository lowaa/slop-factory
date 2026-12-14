#!/usr/bin/env bash
# Runs the shellspec suite for gopins.sh: what CI runs. The bats suites here
# run through bats/run.sh.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

command -v shellspec > /dev/null || {
  echo "spec.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec "$@"
