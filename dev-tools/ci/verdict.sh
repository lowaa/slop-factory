#!/usr/bin/env bash
# verdict.sh: ci-ok's verdict on a run, from the results of the jobs it needs.
#
#   exit 0  every job passed, or was skipped as unaffected
#   exit 1  a job failed, or was cancelled after it started
#   exit 3  not a full pass: every job that ran passed, but a macOS job never
#           got a machine (GitHub cancels one it can't place in time)
#
# Whether to merge past an exit 3 is for whoever merges; this only makes sure
# it can't be mistaken for either of the others. A cancelled job counts as
# never started only when GitHub's record of it says so: with no record, or
# for a Linux job, it is a failure.
#
# Environment: NEEDS (the needs context as JSON), RUN_ID, GH_REPO, GH_TOKEN,
# and GITHUB_STEP_SUMMARY, where the verdict goes too when set.
set -euo pipefail

# shellcheck source=SCRIPTDIR/gh_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/gh_lib.sh"

[[ -n "${NEEDS:-}" && -n "${RUN_ID:-}" && -n "${GH_REPO:-}" ]] || {
  echo "usage: NEEDS=<json> RUN_ID=<id> GH_REPO=<owner/name> verdict.sh" >&2
  exit 2
}

# say LEVEL TITLE JOB...: a list of jobs as an annotation on the run and in
# its summary.
say() {
  local level="$1" title="$2" list
  shift 2
  list="$(printf -- '- %s\n' "$@")"
  printf '%s:\n%s\n' "${title}" "${list}" >&2
  # An annotation is one line: newlines escaped, and a colon in the title.
  echo "::${level} title=${title//:/%3A}::${list//$'\n'/%0A}"
  [[ -z "${GITHUB_STEP_SUMMARY:-}" ]] || printf '### %s\n\n%s\n\n' "${title}" "${list}" >> "${GITHUB_STEP_SUMMARY}"
}

bad="$(jq -r '
  to_entries[]
  | select(.value.result != "success" and (.key == "changes" or .value.result != "skipped"))
  | "\(.key) \(.value.result)"
' <<< "${NEEDS}")"
[[ -n "${bad}" ]] || exit 0

jobs='[]'
if grep -qE '^macos-[^ ]+ (cancelled|abandoned)$' <<< "${bad}"; then
  jobs="$(run_jobs "${RUN_ID}")" || {
    echo "verdict.sh: could not read the run's jobs: a cancelled one counts as failed" >&2
    jobs='[]'
  }
fi

failed=() waiting=()
while read -r key result; do
  # The needs context has a job's key, GitHub's record its name: macos-x is
  # named "macos (x)", which verdict_spec.sh holds ci.yml to.
  # The needs context calls a job GitHub gave up placing "abandoned"; its
  # record calls that, and one cancelled while it waited, "cancelled".
  if [[ "${key}" == macos-* && "${result}" =~ ^(cancelled|abandoned)$ ]] &&
    jq -e --arg name "macos (${key#macos-})" "${JQ_NEVER_STARTED}"'
      map(select(.name == $name)) | length == 1 and (.[0] | never_started)
    ' <<< "${jobs}" > /dev/null; then
    waiting+=("${key}")
  else
    failed+=("${key}: ${result}")
  fi
done <<< "${bad}"

if ((${#waiting[@]})); then
  say warning "Not a full pass: never got a macOS machine" "${waiting[@]}"
fi
if ((${#failed[@]})); then
  say error "Failed" "${failed[@]}"
  exit 1
fi
echo "Every job that ran passed."
exit 3
