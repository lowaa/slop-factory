#!/usr/bin/env bash
# The kanban UI's checks: types, the production build, and the browser tests
# (every one mocks the API, so no daemon is needed).
#
#   slop-bot/web/test.sh [PLAYWRIGHT ARGS...]
#
# Needs the root's node_modules (npm ci) for Playwright, and its Chromium
# (npx playwright install chromium).
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

# This directory isn't one of the root's npm workspaces: it has its own lockfile.
npm ci --ignore-scripts --no-audit --no-fund
npm run typecheck
npm run build
SLOP_WEB_BUILT=1 SLOP_WEB_PORT="${SLOP_WEB_PORT:-4173}" npm test -- "$@"
