# shellcheck shell=bash
# Loaded by shellspec before every spec (.shellspec's --require).

# CI sets GITHUB_EVENT_NAME, and affected.sh runs everything for most
# values of it: the specs that want it set it themselves (with_event).
unset GITHUB_EVENT_NAME

# AFFECTED_SH is the script under test; a negative run points it at a
# deliberately broken copy.
AFFECTED_SH="${AFFECTED_SH:-${SHELLSPEC_PROJECT_ROOT}/affected.sh}"
# The repo the specs run in, for the specs about the real dependency graph.
AFFECTED_REAL_ROOT="$(cd "${SHELLSPEC_PROJECT_ROOT}/../.." && pwd)"
export AFFECTED_SH AFFECTED_REAL_ROOT

# git_in DIR ARGS...: git in DIR with an identity and no signing, without
# touching any git config.
git_in() {
  local dir="$1"
  shift
  git -C "${dir}" -c user.name=spec -c user.email=spec@example.com -c commit.gpgsign=false -c gc.auto=0 -c maintenance.auto=false "$@"
}

# write_file FILE CONTENT: FILE under the scratch repo, parents made.
write_file() {
  mkdir -p "$(dirname "${REPO}/$1")"
  printf '%s\n' "$2" > "${REPO}/$1"
}

# scratch_setup: a tiny repo laid out like the real one, committed as the
# base ($BASE), and AFFECTED_ROOT pointed at it. Its branch is "trunk", not
# main, so the specs choose whether there is a main to find a merge-base
# with. Projects:
#   lib-a <- lib-b <- app   Go modules (lib-b also requires a third party)
#   web/kit <- web/ui       npm workspaces
#   solo                    only in projects.txt; its test.sh reads ../fixtures
#   own                     only in projects.txt; its Dockerfile builds from
#                           its own directory
scratch_setup() {
  SCRATCH="$(mktemp -d)"
  REPO="${SCRATCH}/repo"
  mkdir -p "${REPO}"
  git -C "${REPO}" init -q -b trunk

  write_file go.work 'go 1.24

use (
	./lib-a
	./lib-b
	./app
	./dev-tools/quality
)'
  write_file lib-a/go.mod 'module example.com/r/lib-a

go 1.24'
  write_file lib-b/go.mod 'module example.com/r/lib-b

go 1.24

require (
	example.com/r/lib-a v0.0.0
	github.com/third/party v1.2.3
)'
  write_file app/go.mod 'module example.com/r/app

go 1.24

require example.com/r/lib-b v0.0.0'
  write_file dev-tools/quality/go.mod 'module example.com/r/quality

go 1.24'
  write_file lib-a/a.go 'package liba'
  write_file lib-b/b.go 'package libb'
  write_file app/main.go 'package main'

  write_file package.json '{"name":"root","workspaces":["web/ui","web/kit"]}'
  write_file package-lock.json '{}'
  write_file web/kit/package.json '{"name":"@r/kit"}'
  write_file web/ui/package.json '{"name":"@r/ui","dependencies":{"@r/kit":"*","left-pad":"1"}}'
  write_file web/kit/index.ts 'export {}'
  write_file web/ui/index.ts 'export {}'

  write_file dev-tools/lint/projects.txt '# runner directory
go lib-a
go lib-b
go app
go dev-tools/quality
oxlint web/ui
oxlint web/kit
ruff solo
ruff own'
  write_file dev-tools/lint/go.sh '#!/usr/bin/env bash'

  # Built from the repo root, as what CI's test.sh images do.
  write_file app/Dockerfile 'FROM scratch
COPY --chown=x:x shared-data/cases.json ./shared-data/
COPY app ./app'
  write_file shared-data/cases.json '{}'
  # Built from its own directory: copies only what is already its own.
  write_file own/Dockerfile 'FROM scratch
COPY go.mod ./
COPY . .'
  write_file own/go.mod 'module example.com/r/own'
  write_file own/main.txt 'own'

  write_file lib-a/test.sh '#!/usr/bin/env bash
../dev-tools/lint/go.sh .'
  write_file solo/test.sh '#!/usr/bin/env bash
cat ../fixtures/thing.json'
  write_file fixtures/thing.json '{}'
  write_file solo/main.txt 'solo'

  write_file README.md '# repo'
  write_file LICENSE 'MIT'
  write_file stylelint.config.mjs 'export default {}'
  write_file app/docs/guide.md '# guide'

  git_in "${REPO}" add -A
  git_in "${REPO}" commit -q -m base
  BASE="$(git -C "${REPO}" rev-parse HEAD)"
  export AFFECTED_ROOT="${REPO}"
}

scratch_cleanup() {
  rm -rf "${SCRATCH}"
}

# change FILE...: append a line to each (creating it) and commit.
change() {
  local f
  for f in "$@"; do
    mkdir -p "$(dirname "${REPO}/${f}")"
    echo "change" >> "${REPO}/${f}"
  done
  git_in "${REPO}" add -A
  git_in "${REPO}" commit -q -m change
}

# remove FILE...: delete each and commit.
remove() {
  git_in "${REPO}" rm -q "$@"
  git_in "${REPO}" commit -q -m remove
}

# rename FROM TO: move a file and commit.
rename() {
  mkdir -p "$(dirname "${REPO}/$2")"
  git_in "${REPO}" mv "$1" "$2"
  git_in "${REPO}" commit -q -m rename
}

# affected ARGS...: the script against the scratch repo, from $BASE.
affected() {
  "${AFFECTED_SH}" "--base=${BASE}" "$@"
}

# with_event NAME ARGS...: affected, as the workflow event NAME.
with_event() {
  local name="$1"
  shift
  GITHUB_EVENT_NAME="${name}" affected "$@"
}

# macos_setup: main's macOS runs as GitHub would answer for them, behind a gh
# stub: the runs from runs.json, a run's jobs from jobs_<id>.json, the tag from
# tag.json, an open issue's number and body from STUB_OPEN and STUB_BODY, how
# a commit compares with the tag's from STUB_COMPARE.
# Every write is only logged.
macos_setup() {
  SCRATCH="$(mktemp -d)"
  mkdir -p "${SCRATCH}/bin"
  export STUB_DIR="${SCRATCH}" STUB_OPEN='' STUB_BODY='' STUB_COMPARE=ahead GH_REPO=o/r NOW=1000000000
  : > "${SCRATCH}/writes"
  echo '{"workflow_runs":[]}' > "${SCRATCH}/runs.json"
  echo '[]' > "${SCRATCH}/tag.json"
  cat > "${SCRATCH}/bin/gh" << 'STUB'
#!/usr/bin/env bash
case "$*" in
  *'-X POST'* | *'-X PATCH'* | 'issue create'* | 'issue close'*) echo "gh $*" >> "${STUB_DIR}/writes" ;;
  *'/workflows/macos.yml/runs?branch=main&'*) cat "${STUB_DIR}/runs.json" ;;
  *'/jobs?'*)
    all="$*"
    id="${all##*/runs/}"
    cat "${STUB_DIR}/jobs_${id%%/*}.json"
    ;;
  *'/compare/'*) echo "${STUB_COMPARE}" ;;
  *'/git/matching-refs/tags/slop-bot-macos-ok') cat "${STUB_DIR}/tag.json" ;;
  'issue list'*) [[ -z "${STUB_OPEN}" ]] || echo "${STUB_OPEN}" ;;
  'issue view'*) echo "${STUB_BODY}" ;;
  *) echo "unexpected: gh $*" >&2; exit 1 ;;
esac
STUB
  chmod +x "${SCRATCH}/bin/gh"
  PATH="${SCRATCH}/bin:${PATH}"
}

# past_run ID STATUS DAYS_AGO JOB=STATE...: a run on main, given newest first,
# of the commit sha<ID>, for a ${EVENT:-push}. A job is on macOS unless it is
# changes; STATE is ok, failed, partial (cancelled part-way), waiting (never
# started), skipped or going.
past_run() {
  local id="$1" status="$2" at=$((NOW - $3 * 86400)) all
  shift 3
  all="$(jq --argjson id "${id}" --arg s "${status}" --argjson at "${at}" --arg event "${EVENT:-push}" \
    '.workflow_runs += [{id: $id, status: $s, event: $event, created_at: ($at | todateiso8601),
      head_sha: "sha\($id)", display_title: "Merge #\($id)", html_url: "https://example.test/\($id)"}]' "${SCRATCH}/runs.json")"
  echo "${all}" > "${SCRATCH}/runs.json"
  (($# == 0)) || printf '%s\n' "$@" | jq -R 'split("=") as [$name, $state] | {
    id: ("\($name)" | explode | add), name: $name,
    labels: [if $name == "changes" then "ubuntu-latest" else "macos-15" end],
    conclusion: {ok: "success", failed: "failure", partial: "cancelled", waiting: "cancelled", skipped: "skipped"}[$state],
    runner_id: (if $state == "waiting" or $state == "skipped" then 0 else 5 end),
    steps: (if $state == "waiting" or $state == "skipped" then [] else [{}] end)}' |
    jq -s --arg run "${id}" '{jobs: map(.html_url = "https://example.test/\($run)/job/\(.id)")}' > "${SCRATCH}/jobs_${id}.json"
  [[ -f "${SCRATCH}/jobs_${id}.json" ]] || echo '{"jobs":[]}' > "${SCRATCH}/jobs_${id}.json"
}

macos_cleanup() { rm -rf "${SCRATCH}"; }
macos_writes() { cat "${SCRATCH}/writes"; }
