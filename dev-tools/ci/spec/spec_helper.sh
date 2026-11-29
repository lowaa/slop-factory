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
