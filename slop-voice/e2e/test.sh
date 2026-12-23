#!/usr/bin/env bash
# The voice client in a real browser against slop-voice-test, through an
# HTTPS gateway: lint, types and the scenarios. Arguments go to `node --test`,
# e.g. --test-name-pattern=plain.
#
# Needs the root's node_modules (npm ci), Go, openssl and Playwright's
# Chromium (npx playwright install chromium).
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
app=slop-voice/e2e

dev-tools/lint/oxlint.sh "${app}"
npx stylelint "${app}/page/src/**/*.scss"
npm run typecheck -w "${app}"
npm run build -w "${app}"
npm run test:e2e -w "${app}" -- "$@" voice.e2e.ts
