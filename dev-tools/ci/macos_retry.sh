#!/usr/bin/env bash
# macos_retry.sh: gives main's macOS jobs another go when GitHub had no
# machine for them, and keeps one issue open while one has waited too long.
#
# It looks at the macOS workflow's newest run on main. While that is still
# going there is nothing to retry. Once it is done, its jobs that never ran
# are run again: all at once when every other passed, otherwise one job a
# call, since GitHub's "rerun failed jobs" would also rerun, and might turn
# green, a job that ran and failed (macos_report.sh reports those).
#
# A job has waited since the oldest of main's runs in a row that it never
# started in. Past MACOS_WAIT_DAYS (default 3) the issue is opened; it is
# closed when the newest run is done and no job in it is waiting that long.
#
# Environment: GH_TOKEN (actions: write, issues: write), GH_REPO, and NOW, the
# time in epoch seconds, for the specs.
set -euo pipefail

# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"
shopt -s inherit_errexit
# shellcheck source=SCRIPTDIR/gh_lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/gh_lib.sh"

TITLE="macOS CI jobs on main have not run for days"
[[ -n "${GH_REPO:-}" ]] || {
  echo "usage: GH_REPO=<owner/name> macos_retry.sh" >&2
  exit 2
}
days="${MACOS_WAIT_DAYS:-3}"
cutoff=$((${NOW:-$(date +%s)} - days * 86400))

# One line a run, newest first: id, status, created (epoch), page.
runs="$(main_macos_runs)"
runs="$(jq -r '.[] | [.id, .status, (.created_at | fromdateiso8601), .html_url] | @tsv' <<< "${runs}")"
[[ -n "${runs}" ]] || {
  echo "no macOS run on main"
  exit 0
}
IFS=$'\t' read -r newest newest_status _ newest_url <<< "${runs}"

# macos_jobs RUN_ID: "<id> <waiting|ran|other> <name>" for each macOS job.
macos_jobs() {
  local jobs
  jobs="$(run_jobs "$1")"
  jq -r "${JQ_JOBS}"'
    .[] | select(on_macos)
    | "\(.id) \(if never_ran then "waiting"
        elif .conclusion == "success" or .conclusion == "failure" or .conclusion == "timed_out" then "ran"
        else "other" end) \(.name)"
  ' <<< "${jobs}"
}

# retry: the newest run's waiting jobs, again.
retry() {
  local jobs others waiting id
  jobs="$(run_jobs "${newest}")"
  waiting="$(jq -r "${JQ_JOBS}"'
    .[] | select(on_macos and never_ran) | "\(.id) \(.name)"' <<< "${jobs}")"
  [[ -n "${waiting}" ]] || {
    echo "every macOS job of ${newest_url} got a machine"
    return
  }
  # Only the macOS jobs: a changes job that failed should rerun, as it is
  # why the others were skipped.
  others="$(jq -r "${JQ_JOBS}"'
    .[] | select(on_macos and (never_ran | not) and .conclusion != "success") | .name' <<< "${jobs}")"
  if [[ -z "${others}" ]]; then
    printf 'rerunning in %s:\n%s\n' "${newest_url}" "${waiting}"
    gh api -X POST "repos/${GH_REPO}/actions/runs/${newest}/rerun-failed-jobs" > /dev/null
  else
    id="${waiting%% *}"
    printf 'rerunning only %s in %s, where these went wrong too:\n%s\n' "${waiting%%$'\n'*}" "${newest_url}" "${others}"
    gh api -X POST "repos/${GH_REPO}/actions/jobs/${id}/rerun" > /dev/null
  fi
}

# overdue: the jobs waiting since before the cutoff, a name a line. Goes
# back through the finished runs only as far as it needs to.
overdue() {
  local id status created jobs state name first=1
  local -A since=()
  while IFS=$'\t' read -r id status created _; do
    [[ "${status}" == completed ]] || continue
    jobs="$(macos_jobs "${id}")"
    while read -r _ state name; do
      [[ -n "${name}" ]] || continue
      if [[ "${state}" == waiting && (-n "${first}" || -n "${since["${name}"]:-}") ]]; then
        since["${name}"]="${created}"
      elif [[ "${state}" == ran ]]; then
        unset "since[${name}]"
      fi
    done <<< "${jobs}"
    first=""
    for name in "${!since[@]}"; do
      # Not ((...)): it would evaluate the name's own characters.
      [[ "${since["${name}"]}" -gt "${cutoff}" ]] || {
        echo "${name}"
        unset "since[${name}]"
      }
    done
    ((${#since[@]})) || break
  done <<< "${runs}"
}

late="$(overdue | sort)"
issue="$(open_issue "${TITLE}")"
if [[ -n "${late}" && -z "${issue}" ]]; then
  gh issue create --title "${TITLE}" --body "GitHub has had no machine for these for over ${days} days, so what they check on a Mac is unchecked on main:

- ${late//$'\n'/$'\n'- }

Newest run: ${newest_url}. The macos-retry workflow keeps trying, and closes this once none has waited that long."
elif [[ -z "${late}" && -n "${issue}" && "${newest_status}" == completed ]]; then
  gh issue close "${issue}" --comment "They have run again: ${newest_url}"
fi

if [[ "${newest_status}" == completed ]]; then
  retry
else
  echo "${newest_url} is ${newest_status}: nothing to retry yet"
fi
