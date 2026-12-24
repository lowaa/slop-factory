#!/usr/bin/env bash
# nightly_report.sh: the nightly full ci run's verdict as an issue. Main's own
# runs test only what each merge affects; the nightly one runs everything, so
# it is where a change affected.sh didn't follow shows up.
#
#   - A failing run opens an issue naming it, unless one is open already.
#   - A passing run closes that issue.
#
# Environment: GH_TOKEN (issues: write), GH_REPO, RESULT (ci-ok's result),
# RUN_URL and SHA (the run's).
set -euo pipefail

# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"
shopt -s inherit_errexit
# shellcheck source=SCRIPTDIR/gh_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/gh_lib.sh"

TITLE="Nightly ci run failing on main"

for var in GH_REPO RESULT RUN_URL SHA; do
  [[ -n "${!var:-}" ]] || {
    echo "usage: GH_REPO=<owner/name> RESULT=<ci-ok's result> RUN_URL=<url> SHA=<commit> nightly_report.sh" >&2
    exit 2
  }
done

issue="$(open_issue "${TITLE}")"
if [[ "${RESULT}" == success ]]; then
  if [[ -n "${issue}" ]]; then
    gh issue close "${issue}" --comment "Passes again on ${SHA} ([run](${RUN_URL}))."
    echo "nightly_report.sh: passed; closed #${issue}"
  else
    echo "nightly_report.sh: passed"
  fi
  exit 0
fi

if [[ -n "${issue}" ]]; then
  echo "nightly_report.sh: ${RESULT}; #${issue} is open already"
  exit 0
fi
gh issue create --title "${TITLE}" --body "The nightly run of every ci job failed (${RESULT}) on ${SHA}: [the run](${RUN_URL}).

Each merge's own run on main tests only the projects it affects, so this is a failure none of them saw: a dependency dev-tools/ci/affected.sh doesn't follow, or a flaky test. This issue closes itself when a nightly run passes."
echo "nightly_report.sh: ${RESULT}; opened an issue"
