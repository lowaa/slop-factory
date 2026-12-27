#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
app=slop-bot/web-console
case "${1:-}" in
  '' | unit | storybook) ;;
  *) exit 2 ;;
esac

if [[ ${1:-} != storybook ]]; then
  dev-tools/lint/oxlint.sh "${app}"
  node dev-tools/style-check/stylelint_ratchet/ratchet.mjs "${app}"
  for check in lint typecheck test build; do
    npm run "${check}" -w "${app}"
  done
  diff -r "${app}/dist" slop-bot/internal/webapi/dist
fi
if [[ ${1:-} != unit ]]; then
  dev-tools/browser/own_network.sh npm run test:storybook -w "${app}"
  dev-tools/browser/own_network.sh npm run test:browser -w "${app}"
fi
