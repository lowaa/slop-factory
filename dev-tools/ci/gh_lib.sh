# shellcheck shell=bash
# What the CI scripts ask GitHub, sourced by them. Needs gh with GH_TOKEN,
# and GH_REPO ("owner/name").

# never_started, for jq: whether a job was cancelled without getting a
# machine. GitHub gives a job its runner before its first step, so either one
# means it started, and a job cancelled part-way is not one of these.
# shellcheck disable=SC2034 # the sourcing scripts read it
JQ_NEVER_STARTED='def never_started:
  .conclusion == "cancelled" and (.runner_id // 0) == 0 and (.steps // [] | length) == 0;'

# run_jobs RUN_ID: the run's jobs as a JSON array, each from its latest attempt.
run_jobs() {
  local pages
  pages="$(gh api --paginate "repos/${GH_REPO}/actions/runs/$1/jobs?filter=latest&per_page=100")" || return 1
  jq -s 'map(.jobs[])' <<< "${pages}"
}

# open_issue TITLE: the number of the open issue with the title, if any.
# Searched by title, then matched exactly, as search is fuzzy.
open_issue() {
  gh issue list --state open --search "in:title \"$1\"" --json number,title \
    --jq ".[] | select(.title == \"$1\") | .number" | head -n 1
}
