#!/usr/bin/env bash
# quality_prune.sh: the weekly run on main that records quality
# improvements, so pull requests don't (dev-tools/quality/README.md, "Who
# records an improvement"). Every pull request that ran --prune changed
# quality_baseline/, and so conflicted with every other that did.
#
#   projects        the projects with a quality.sh, as a JSON array
#   run PROJECT OUT PROJECT/quality.sh --prune over several runs, counting
#                   only what every run covers; on success its baselines go
#                   to OUT/baselines/, with OUT/commit naming what was measured
#   apply DIR       copy the baselines from DIR (what `gh run download`
#                   wrote) into this checkout. Refuses when main has changed
#                   one of those baselines since the run measured it
#   issue DIR       apply DIR, then keep one issue holding the diff and the
#                   commands to turn it into a pull request: opened or
#                   updated (an edit, which notifies no one) when there is
#                   something to record, closed when main has it, quiet
#                   otherwise
#
# Environment:
#   QUALITY_PRUNE_RUNS  the fewest runs a prune takes (default 3); a
#                       project's quality_baseline/coverage_runs can ask more
#   issue: GH_TOKEN, GH_REPO, RUN_ID and RUN_URL; PROJECTS, the JSON array
#   the run measured, to name those that failed
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# QUALITY_PRUNE_ROOT: the specs' scratch repo.
root="$(cd "${QUALITY_PRUNE_ROOT:-${here}/../..}" && pwd)"
title="Weekly quality prune: improvements to record"

usage() {
  sed -n '7,18s/^# \{0,1\}//p' "${BASH_SOURCE[0]}" >&2
  exit 2
}

# projects_list: one project directory a line, relative to the repo.
projects_list() {
  local f
  git -C "${root}" ls-files '*/quality.sh' | while IFS= read -r f; do
    grep -q 'quality_lib.sh' "${root}/${f}" && dirname "${f}"
  done
}

# runs_for PROJECT: max(QUALITY_PRUNE_RUNS, its coverage_runs). One lucky run
# would write into the baseline what timing only sometimes reaches.
runs_for() {
  local want="${QUALITY_PRUNE_RUNS:-3}" f="${root}/$1/quality_baseline/coverage_runs" n
  if [[ -f "${f}" ]]; then
    n="$(grep -v -e '^#' -e '^[[:space:]]*$' "${f}" | head -n 1 | tr -d '[:space:]')"
    [[ "${n}" =~ ^[0-9]+$ ]] && ((n > want)) && want="${n}"
  fi
  echo "${want}"
}

cmd_run() {
  local project="$1" out="$2" runs
  runs="$(runs_for "${project}")"
  echo "== ${project}/quality.sh --prune --runs=${runs}" >&2
  "${root}/${project}/quality.sh" --prune --runs="${runs}"
  mkdir -p "${out}/baselines/${project}"
  cp -R "${root}/${project}/quality_baseline" "${out}/baselines/${project}/"
  git -C "${root}" rev-parse HEAD > "${out}/commit"
}

# baselines DIR: each downloaded baseline file, as "<source> <repo path>".
# Only a known project's quality_baseline/ files: the paths come from an
# artifact, not from this checkout.
baselines() {
  local dir="$1" f rel project
  local -A known=()
  while IFS= read -r project; do known[${project}]=1; done < <(projects_list)
  while IFS= read -r f; do
    rel="${f#*/baselines/}"
    project="${rel%/quality_baseline/*}"
    if [[ -z "${known[${project}]:-}" || ! "${rel#"${project}"/quality_baseline/}" =~ ^[A-Za-z0-9_.-]+$ ]]; then
      echo "quality_prune.sh: ${f}: not a project's quality_baseline/ file" >&2
      return 1
    fi
    echo "${f} ${rel}"
  done < <(find "${dir}" -type f -path '*/baselines/*/quality_baseline/*' | sort)
}

# measured_at DIR: the one commit the downloaded baselines were measured at.
measured_at() {
  local commits
  commits="$(find "$1" -type f -name commit -exec cat {} + | sort -u)"
  [[ -n "${commits}" && "${commits}" != *$'\n'* ]] || {
    echo "quality_prune.sh: $1: want the baselines of one run, with its commit file" >&2
    return 1
  }
  echo "${commits}"
}

cmd_apply() {
  local dir="$1" list commit src rel moved=()
  list="$(baselines "${dir}")"
  [[ -n "${list}" ]] || {
    echo "quality_prune.sh: ${dir}: no baselines (did every project's prune fail?)" >&2
    return 1
  }
  commit="$(measured_at "${dir}")"
  git -C "${root}" cat-file -e "${commit}^{commit}" 2> /dev/null || {
    echo "quality_prune.sh: the run measured ${commit}, which this checkout doesn't have: git fetch origin" >&2
    return 1
  }
  # Copying over a baseline main has changed since (a --sync, a deliberate
  # rebaseline) would undo that change.
  while read -r src rel; do
    git -C "${root}" diff --quiet "${commit}" -- "${rel}" || moved+=("${rel}")
  done <<< "${list}"
  ((${#moved[@]} == 0)) || {
    printf 'quality_prune.sh: changed since the run measured %s: %s\n' "${commit}" "${moved[*]}" >&2
    echo "quality_prune.sh: run the quality-prune workflow again (gh workflow run quality_prune.yml) and apply its result" >&2
    return 1
  }
  while read -r src rel; do
    cp "${src}" "${root}/${rel}"
  done <<< "${list}"
}

# unmeasured: the projects in PROJECTS with no baselines downloaded.
unmeasured() {
  local dir="$1" p
  jq -r '.[]' <<< "${PROJECTS:-[]}" | while IFS= read -r p; do
    [[ -d "${dir}" ]] && find "${dir}" -type d -path "*/baselines/${p}/quality_baseline" | grep -q . || echo "${p}"
  done
}

# issue_body DIFF MISSING NUMBER: the issue's text. Its last line marks the
# run and the diff: each new run refreshes the body, since the commands name
# its artifacts and an older run's expire, but a rerun of one leaves it.
issue_body() {
  local diff="$1" missing="$2" n="$3" tmp shown="${1}"
  tmp="\${TMPDIR:-/tmp}/quality-prune-${RUN_ID}"
  # An issue body holds 65536 characters.
  ((${#shown} <= 50000)) || shown="${diff:0:50000}"$'\n'"... (cut: the run's artifacts hold all of it)"
  cat << EOF
The [weekly quality prune](${RUN_URL}) measured main several times on GitHub's runners and found improvements the baselines don't record yet. Pull requests leave them alone (dev-tools/quality/README.md); one pull request records them all:

\`\`\`sh
git fetch origin
git switch -c quality/prune-${RUN_ID} origin/main
gh run download ${RUN_ID} -R ${GH_REPO} -p 'quality-baseline-*' -D "${tmp}"
dev-tools/ci/quality_prune.sh apply "${tmp}"
git commit -am "quality: record the weekly prune's improvements (run ${RUN_ID})"
git push -u origin HEAD
gh pr create --title "quality: record the weekly prune's improvements" --body "From ${RUN_URL}. Closes #${n:-<this issue>}."
\`\`\`

\`apply\` refuses if main changed one of these baselines since the run; run the workflow again then (\`gh workflow run quality_prune.yml\`). The artifacts last 30 days. This issue closes when main has these numbers.
${missing:+
Not measured this run (its prune failed; see the run): ${missing//$'\n'/, }
}
\`\`\`diff
${shown}
\`\`\`

<!-- quality-prune run ${RUN_ID} diff $(printf '%s' "${diff}" | sha256sum | cut -c1-16) -->
EOF
}

cmd_issue() {
  local dir="$1" diff missing n body
  [[ -n "${RUN_ID:-}" && -n "${RUN_URL:-}" && -n "${GH_REPO:-}" ]] || {
    echo "quality_prune.sh issue: needs RUN_ID, RUN_URL and GH_REPO" >&2
    return 2
  }
  # shellcheck source=SCRIPTDIR/gh_lib.sh
  . "${here}/gh_lib.sh"
  missing="$(unmeasured "${dir}")"
  # Nothing measured says nothing about main: the run's failure is the news.
  cmd_apply "${dir}" || return
  diff="$(git -C "${root}" diff -- ':(glob)**/quality_baseline/**')"
  n="$(open_issue "${title}")"
  if [[ -z "${diff}" ]]; then
    # Only a run that measured every project knows main has them all.
    [[ -z "${n}" || -n "${missing}" ]] || gh issue close "${n}" --comment "Main has these numbers: ${RUN_URL}"
    return 0
  fi
  body="$(issue_body "${diff}" "${missing}" "${n}")"
  if [[ -z "${n}" ]]; then
    n="$(gh issue create --title "${title}" --body "${body}")"
    n="${n##*/}"
    gh issue edit "${n}" --body "$(issue_body "${diff}" "${missing}" "${n}")"
  elif [[ "$(gh issue view "${n}" --json body --jq .body | tail -n 1)" != "$(tail -n 1 <<< "${body}")" ]]; then
    gh issue edit "${n}" --body "${body}"
  fi
}

(($# >= 1)) || usage
case "$1" in
  projects)
    (($# == 1)) || usage
    projects_list | jq -R . | jq -cs .
    ;;
  run)
    (($# == 3)) || usage
    cmd_run "$2" "$3"
    ;;
  apply)
    (($# == 2)) || usage
    cmd_apply "$2"
    ;;
  issue)
    (($# == 2)) || usage
    cmd_issue "$2"
    ;;
  *) usage ;;
esac
