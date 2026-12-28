#!/usr/bin/env bash
# mutation_issue.sh RESULT: keeps one GitHub issue in step with the weekly
# mutation run, so a failing run is seen within the week. Failing runs went
# unnoticed for a month: a scheduled run's failure mails only whoever last
# edited the cron line.
#
#   failure  open the issue, or comment on it when it is already open
#   success  close it, with a comment, when one is open
#   other    (cancelled, skipped) nothing
#
# Needs gh with GH_TOKEN, and RUN_URL, the run's page. GH_REPO, as gh reads
# it, names the repository when the working directory isn't a checkout.
set -euo pipefail

title="The weekly mutation run is failing"

result="${1:-}"
[[ -n "${result}" && -n "${RUN_URL:-}" ]] || {
  echo "usage: RUN_URL=<run page> mutation_issue.sh success|failure|..." >&2
  exit 2
}

# shellcheck source=SCRIPTDIR/gh_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/gh_lib.sh"

case "${result}" in
  failure)
    n="$(open_issue "${title}")"
    if [[ -n "${n}" ]]; then
      gh issue comment "${n}" --body "Failed again: ${RUN_URL}"
    else
      gh issue create --title "${title}" --body "The whole mutation run on main failed: ${RUN_URL}

The job's log says which packages weren't measured or regressed, and the run's \`mutation-report-*\` artifact has each package's gremlins log and survivors. See dev-tools/mutation/README.md. This issue closes itself on the next green run."
    fi
    ;;
  success)
    n="$(open_issue "${title}")"
    [[ -z "${n}" ]] || gh issue close "${n}" --comment "Green again: ${RUN_URL}"
    ;;
  *) echo "mutation_issue.sh: nothing to do for a run that is ${result}" >&2 ;;
esac
