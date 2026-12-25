#!/usr/bin/env bash
# The kanban UI's checks: lint, types, the production build, and the browser
# tests (every one mocks the API, so no daemon is needed).
#
# CI runs this for a change to what it names with ../ too
# (dev-tools/ci/affected.sh): ../webapi/gen has the page's client for the API.
#
#   slop-bot/web-kanban/test.sh [PLAYWRIGHT ARGS...]
#
# Needs the root's node_modules (npm ci) and Playwright's Chromium
# (npx playwright install chromium).
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
app=slop-bot/web-kanban

dev-tools/lint/oxlint.sh "${app}"
node dev-tools/style-check/stylelint_ratchet/ratchet.mjs "${app}"
npm run typecheck -w "${app}"
npm run test:unit -w "${app}"
npm run build -w "${app}"
# The build in the binary is this source's: npm run package writes it.
(cd "${app}" && diff -r dist ../internal/webapi/kanban_dist)
SLOP_WEB_BUILT=1 SLOP_WEB_PORT="${SLOP_WEB_PORT:-4173}" npm test -w "${app}" -- "$@"
