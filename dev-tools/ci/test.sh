#!/usr/bin/env bash
# Run the CI selection, kit fixture, shared test_lib and own_network specs.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

command -v shellspec > /dev/null || {
  echo "test.sh: shellspec is not installed: see dev-tools/quality/README.md" >&2
  exit 127
}
if (($#)); then
  shellspec "$@"
else
  shellspec
  # dev-tools' own specs, which this directory's do not cover.
  (cd .. && shellspec spec/test_lib_spec.sh spec/own_network_spec.sh)
fi
