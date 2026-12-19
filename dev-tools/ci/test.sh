#!/usr/bin/env bash
# Run the CI selection and kit fixture specs.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
shellspec "$@"
