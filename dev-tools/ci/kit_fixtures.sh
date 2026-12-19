#!/usr/bin/env bash
# The JS test image has no Go module cache. Keep its inputs byte-for-byte
# identical to the kit version selected by the root workspace.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

if (($# > 1)) || { (($# == 1)) && [[ "$1" != --update ]]; }; then
  echo "usage: kit_fixtures.sh [--update]" >&2
  exit 2
fi

# go list -m alone can return an empty Dir on a cold cache.
kit="$(go mod download -json github.com/lowaa/go-server-kit | jq -er '.Dir | strings | select(length > 0)')"
fixtures=(
  auth/login/testdata/local_redirect_cases.json
  privacy/inventory/testdata/cookie_table.golden.md
  privacy/inventory/testdata/data_flow.golden.md
  privacy/inventory/testdata/retention.golden.md
  privacy/inventory/testdata/sub_processors.golden.md
)

for path in "${fixtures[@]}"; do
  copy="testdata/go-server-kit/${path}"
  if [[ "${1:-}" == --update ]]; then
    mkdir -p "$(dirname "${copy}")"
    install -m 644 "${kit}/${path}" "${copy}"
  elif ! cmp -s "${kit}/${path}" "${copy}"; then
    echo "Refresh ${copy} with dev-tools/ci/kit_fixtures.sh --update" >&2
    exit 1
  fi
done
