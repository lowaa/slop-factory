# shellcheck shell=bash
# What the CI scripts ask GitHub, sourced by them. Needs gh with GH_TOKEN,
# and GH_REPO ("owner/name").

# For jq, on a job of the macOS workflow (macos.yml) on main:
#   on_macos       whether it is a macOS job
#   never_started  whether it was cancelled without getting a machine. GitHub
#                  gives a job its runner before its first step, so either
#                  one means it started, and a job cancelled part-way is not
#                  one of these.
#   never_ran      never_started, or skipped: main skips none by choice, so
#                  the changes job before it didn't pass.
# shellcheck disable=SC2034 # the sourcing scripts read it
JQ_JOBS='
  def on_macos: any(.labels[]?; startswith("macos"));
  def never_started:
    .conclusion == "cancelled" and (.runner_id // 0) == 0 and (.steps // [] | length) == 0;
  def never_ran: never_started or .conclusion == "skipped";'

# main_macos_runs: the macOS workflow's last 100 runs on main as a JSON array,
# newest first. By event, as branch=main also matches a pull request from a
# fork's main.
main_macos_runs() {
  local runs
  runs="$(gh api "repos/${GH_REPO}/actions/workflows/macos.yml/runs?branch=main&per_page=100")" || return 1
  jq '.workflow_runs | map(select(.event == "push" or .event == "workflow_dispatch"))' <<< "${runs}"
}

# run_jobs RUN_ID: the run's jobs as a JSON array, each from its latest attempt.
run_jobs() {
  local pages
  pages="$(gh api --paginate "repos/${GH_REPO}/actions/runs/$1/jobs?filter=latest&per_page=100")" || return 1
  jq -s 'map(.jobs[])' <<< "${pages}"
}

# open_issue TITLE: the number of the open issue with the title, if any.
# Listed, not searched: search lags behind, and would miss one just opened.
open_issue() {
  gh issue list --state open --limit 1000 --json number,title \
    --jq "map(select(.title == \"$1\"))[0].number // empty"
}
