#!/usr/bin/env bash
# The voice client in a real browser against slop-voice-test, through an
# HTTPS gateway: lint, types and the scenarios. Then the installed service
# (install/run.sh). Arguments go to `node --test`, e.g.
# --test-name-pattern=plain, and leave the installed service out.
#
# Needs the root's node_modules (npm ci), Go, Docker, openssl and Playwright's
# Chromium (npx playwright install chromium).
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
app=slop-voice/e2e

dev-tools/lint/oxlint.sh "${app}"
npx stylelint "${app}/page/src/**/*.scss"
npm run typecheck -w "${app}"
npm run build -w "${app}"
npm run test:e2e -w "${app}" -- "$@" voice.e2e.ts
if ((! $#)); then "${app}/install/run.sh"; fi
