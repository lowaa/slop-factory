#!/usr/bin/env bash
#
# Browser tooling: headless Playwright Chromium by default (no windows, GPU
# via ANGLE/GL). Set CHROMIUM_CDP_URL (+ CHROMIUM_CDP_TOKEN) to use a remote
# CDP endpoint instead, or BROWSER_BACKEND=cdp for local http://127.0.0.1:9222.
#
#   browser.sh check
#   browser.sh shot <url> <out.png> [--viewport=desktop|mobile|WxH] [--full-page]
#   browser.sh eval <url> <expression> [--viewport=desktop|mobile|WxH]
#   browser.sh test [playwright test args...]
#
# browser.sh test runs the shared smoke spec in dev-tools/browser against both
# desktop and mobile viewports. Add a UI project's own playwright.config.mjs
# that imports ./fixture.mjs to run app tests the same way.
set -euo pipefail
export LC_ALL=C
# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${HERE}/../.." && pwd)"

usage() {
  sed -n '2,/^set -euo/{/^set -euo/d;p}' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&2
  exit 2
}

run_test() {
  local has_config=0
  local arg
  for arg in "$@"; do
    [[ "${arg}" == -c || "${arg}" == --config || "${arg}" == --config=* ]] && has_config=1
  done
  if ((has_config == 0)); then
    set -- -c "${HERE}/playwright.config.mjs" "$@"
  fi
  exec ./node_modules/.bin/playwright test "$@"
}

command="${1:-}"
(($#)) && shift
case "${command}" in
  check | shot | eval)
    exec node "${HERE}/cli.mjs" "${command}" "$@"
    ;;
  test)
    cd "${ROOT}"
    run_test "$@"
    ;;
  '') usage ;;
  *) usage ;;
esac
