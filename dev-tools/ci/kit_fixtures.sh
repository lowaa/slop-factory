#!/usr/bin/env bash
# The JS test image has no Go module cache. Keep its inputs byte-for-byte
# identical to the kit version selected by the root workspace.
#
# A fixture is compared only while the package whose tests read it is
# tested: one js-components/parked.txt lists may drift without failing CI on
# a kit release. --update refreshes every fixture, parked or not.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

if (($# > 1)) || { (($# == 1)) && [[ "$1" != --update ]]; }; then
  echo "usage: kit_fixtures.sh [--update]" >&2
  exit 2
fi

# go list -m alone can return an empty Dir on a cold cache.
kit="$(go mod download -json github.com/lowaa/go-server-kit | jq -er '.Dir | strings | select(length > 0)')"
# "<path in the kit> <the package whose tests read it>"
fixtures=(
  "auth/login/testdata/local_redirect_cases.json js-components/router"
  "privacy/inventory/testdata/cookie_table.golden.md js-components/privacy"
  "privacy/inventory/testdata/data_flow.golden.md js-components/privacy"
  "privacy/inventory/testdata/retention.golden.md js-components/privacy"
  "privacy/inventory/testdata/sub_processors.golden.md js-components/privacy"
)

# Read before looping: a failed read must not pass as nothing parked.
parked="$(sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' js-components/parked.txt)"

for entry in "${fixtures[@]}"; do
  read -r path reader <<< "${entry}"
  copy="testdata/go-server-kit/${path}"
  if [[ "${1:-}" == --update ]]; then
    mkdir -p "$(dirname "${copy}")"
    install -m 644 "${kit}/${path}" "${copy}"
  elif grep -qxF "${reader}" <<< "${parked}"; then
    continue
  elif ! cmp -s "${kit}/${path}" "${copy}"; then
    echo "Refresh ${copy} with dev-tools/ci/kit_fixtures.sh --update" >&2
    exit 1
  fi
done
