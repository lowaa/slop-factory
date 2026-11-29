#!/usr/bin/env bash
# Runs the shellspec suite for affected.sh: what CI runs.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec "$@"
