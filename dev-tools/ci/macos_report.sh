#!/usr/bin/env bash
# macos_report.sh: tells what the macOS jobs found on main, where they run
# after the merge and so stop nobody.
#
#   - One issue for each job whose last result there is a failure, naming the
#     merge it first failed on. Closed when the job passes again.
#   - The tag slop-bot-macos-ok, on the newest commit slop-bot's jobs all
#     passed on, for a Mac user to upgrade to. It only moves forward.
#
# A job's result is that of its latest attempt in the newest run it ran in: a
# job still waiting, or that never got a machine, says nothing
# (macos_retry.sh sees to those). One cancelled part-way counts as failed: on
# main that is a hang that hit its time limit, or somebody stopping it.
#
# Environment: GH_TOKEN (contents: write, actions: read, issues: write) and
# GH_REPO.
set -euo pipefail

# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"
shopt -s inherit_errexit
# shellcheck source=SCRIPTDIR/gh_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/gh_lib.sh"

# A lightweight tag: `git describe`, which names slop-bot's builds, passes
# over those.
TAG=slop-bot-macos-ok
# slop-bot's own job, and the libraries it is built on.
SLOP_BOT_JOBS=("slop-bot-macos" "macos (go-libraries)")

[[ -n "${GH_REPO:-}" ]] || {
  echo "usage: GH_REPO=<owner/name> macos_report.sh" >&2
  exit 2
}

# The runs, newest first, and what is known of each by its id.
RUNS=()
declare -A SHA=() RUN_LINE=() JOBS=()

load_runs() {
  local runs id sha url title
  runs="$(main_macos_runs)"
  # The title is a merge's subject: no backtick, as it is shown in a pair.
  runs="$(jq -r '.[] | [.id, .head_sha, .html_url, (.display_title | gsub("`"; ""))] | @tsv' <<< "${runs}")"
  while IFS=$'\t' read -r id sha url title; do
    [[ -n "${id}" ]] || continue
    RUNS+=("${id}")
    SHA["${id}"]="${sha}"
    RUN_LINE["${id}"]="${sha} \`${title}\` ([run](${url}))"
  done <<< "${runs}"
}

# load_jobs RUN_ID: its macOS jobs into JOBS, once: "<result> <page> <name>"
# lines, the result passed, failed or none.
load_jobs() {
  [[ -z "${JOBS["$1"]+set}" ]] || return 0
  local jobs
  # Said outright: set -e is off in a function called as a condition.
  jobs="$(run_jobs "$1")" || exit 1
  JOBS["$1"]="$(jq -r "${JQ_JOBS}"'
    .[] | select(on_macos)
    | (if .conclusion == null or never_ran then "none"
       elif .conclusion == "success" then "passed"
       else "failed" end) + " \(.html_url) \(.name)"
  ' <<< "${jobs}")"
}

# job_result RUN_ID JOB: sets RESULT and PAGE. Not printed: a subshell would
# lose what load_jobs keeps.
job_result() {
  local result page name
  RESULT=none PAGE=""
  load_jobs "$1"
  while read -r result page name; do
    [[ "${name}" != "$2" ]] || RESULT="${result}" PAGE="${page}"
  done <<< "${JOBS["$1"]}"
}

# issue_run ISSUE: the id of the run the issue says the job first failed in.
issue_run() {
  local body
  body="$(gh issue view "$1" --json body --jq .body)"
  [[ "${body}" =~ \<!--\ macos-report\ run=([0-9]+)\ --\> ]] || {
    echo 0
    return
  }
  echo "${BASH_REMATCH[1]}"
}

# open_report JOB TITLE RUN_INDEX PAGE: opens the issue for JOB, whose newest
# result is its failure in that run.
open_report() {
  local job="$1" title="$2" first="$3" page="$4" i passed=""
  for ((i = first + 1; i < ${#RUNS[@]}; i++)); do
    job_result "${RUNS[i]}" "${job}"
    case "${RESULT}" in
      failed) first="${i}" page="${PAGE}" ;;
      passed)
        passed="${RUN_LINE["${RUNS[i]}"]}"
        break
        ;;
      *) ;;
    esac
  done
  gh issue create --title "${title}" --body "**Fix this ahead of other slop-bot work:** slop-bot is used on Macs. It doesn't hold up merges.

- First failed on: ${RUN_LINE["${RUNS[first]}"]}, [the job](${page})
- Last passed on: ${passed:-no run on record}

A merge between the two that the job never ran on may be the cause instead. Label the fix's pull request \`macos\` to run the job there. This issue closes itself when the job passes on main.

<!-- macos-report run=${RUNS[first]} -->"
}

# report JOB: its issue, in step with its newest result.
report() {
  local job="$1" title="macOS job failing on main: $1" i run issue since
  for ((i = 0; i < ${#RUNS[@]}; i++)); do
    job_result "${RUNS[i]}" "${job}"
    [[ "${RESULT}" == none ]] || break
  done
  echo "${job}: ${RESULT}"
  [[ "${RESULT}" != none ]] || return 0
  run="${RUNS[i]}"
  issue="$(open_issue "${title}")"
  if [[ "${RESULT}" == failed ]]; then
    [[ -n "${issue}" ]] || open_report "${job}" "${title}" "${i}" "${PAGE}"
  elif [[ -n "${issue}" ]]; then
    # While the run that failed is being rerun, the newest result is a pass
    # from before it, which fixes nothing. Run ids only go up.
    since="$(issue_run "${issue}")"
    ((run < since)) || gh issue close "${issue}" --comment "Passes again on ${RUN_LINE["${run}"]}"
  fi
}

# report_all: every macOS job there is now, by the newest run that has any
# (one replaced while it waited has none).
report_all() {
  local id job
  local -a names=()
  for id in "${RUNS[@]}"; do
    load_jobs "${id}"
    [[ -z "${JOBS["${id}"]}" ]] || {
      mapfile -t names < <(cut -d ' ' -f 3- <<< "${JOBS["${id}"]}")
      break
    }
  done
  for job in "${names[@]}"; do report "${job}"; done
}

# all_passed RUN_ID: whether slop-bot's jobs all passed in it.
all_passed() {
  local job
  for job in "${SLOP_BOT_JOBS[@]}"; do
    job_result "$1" "${job}"
    [[ "${RESULT}" == passed ]] || return 1
  done
}

# ahead FROM TO: whether commit TO comes after FROM.
ahead() {
  local status
  status="$(gh api "repos/${GH_REPO}/compare/$1...$2" --jq .status)" || exit 1
  [[ "${status}" == ahead ]]
}

# move_tag: TAG to the newest commit that passed, if that is after the one it
# is on. Runs from before the tag's own needn't be looked at.
move_tag() {
  local refs now id
  refs="$(gh api "repos/${GH_REPO}/git/matching-refs/tags/${TAG}")"
  now="$(jq -r --arg ref "refs/tags/${TAG}" '.[] | select(.ref == $ref) | .object.sha' <<< "${refs}")"
  for id in "${RUNS[@]}"; do
    [[ "${SHA["${id}"]}" != "${now}" ]] || break
    all_passed "${id}" || continue
    [[ -z "${now}" ]] || ahead "${now}" "${SHA["${id}"]}" || break
    echo "${TAG}: ${SHA["${id}"]}"
    if [[ -n "${now}" ]]; then
      gh api -X PATCH "repos/${GH_REPO}/git/refs/tags/${TAG}" -f sha="${SHA["${id}"]}" -F force=true > /dev/null
    else
      gh api -X POST "repos/${GH_REPO}/git/refs" -f ref="refs/tags/${TAG}" -f sha="${SHA["${id}"]}" > /dev/null
    fi
    return
  done
  echo "${TAG}: nothing newer than ${now:-none} passed"
}

load_runs
report_all
move_tag
