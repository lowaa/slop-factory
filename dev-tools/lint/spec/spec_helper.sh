# shellcheck shell=bash
# Loaded by shellspec before every spec (.shellspec's --require).

# GOPINS_SH is the script under test; a negative run points it at a
# deliberately broken copy.
GOPINS_SH="${GOPINS_SH:-${SHELLSPEC_PROJECT_ROOT}/gopins.sh}"
export GOPINS_SH
# PARKED_MJS likewise, for parked_spec.sh.
PARKED_MJS="${PARKED_MJS:-${SHELLSPEC_PROJECT_ROOT}/parked.mjs}"
export PARKED_MJS
# The scratch go.work names the local toolchain's version, so nothing is
# downloaded.
export GOTOOLCHAIN=local GOFLAGS=

# git_in ARGS...: git in the scratch repo with an identity and no signing,
# without touching any git config.
git_in() {
  git -C "${REPO}" -c user.name=spec -c user.email=spec@example.com -c commit.gpgsign=false -c gc.auto=0 -c maintenance.auto=false "$@"
}

# write_file FILE CONTENT: FILE under the scratch repo, parents made.
write_file() {
  mkdir -p "$(dirname "${REPO}/$1")"
  printf '%s\n' "$2" > "${REPO}/$1"
}

# commit_all MESSAGE: commits everything, each commit a minute after the
# last, so two commits' pseudo-versions differ in their timestamps too.
COMMIT_MINUTE=0
commit_all() {
  COMMIT_MINUTE=$((COMMIT_MINUTE + 1))
  git_in add -A
  GIT_COMMITTER_DATE="2026-01-02T03:$(printf %02d "${COMMIT_MINUTE}"):00Z" git_in commit -q -m "$1"
}

# pseudo_version COMMIT: the version the go command gives that commit.
pseudo_version() {
  local hash
  hash="$(git_in rev-parse "$1")"
  echo "v0.0.0-$(TZ=UTC git_in show -s --format=%cd --date=format-local:%Y%m%d%H%M%S "${hash}")-${hash:0:12}"
}

# pin VERSION: app's require of lib, at VERSION.
pin() {
  (cd "${REPO}/app" && go mod edit -require="example.com/r/lib@$1")
}

# require_in DIR MODULE VERSION: DIR's require of a module from another repo,
# written as text so that VERSION may carry an "// indirect".
require_in() {
  printf 'require %s %s\n' "$2" "$3" >> "${REPO}/$1/go.mod"
}

# scratch_setup: a repo of three workspace modules, app requiring lib and
# lib/nested nested in lib, with app pinned at the commit of lib it has
# ($LIB_COMMIT) and that pin committed.
scratch_setup() {
  REPO="$(mktemp -d)"
  export LINT_REPO="${REPO}"
  git_in init -q -b main
  write_file go.work "go $(go env GOVERSION | sed 's/^go//')

use (
	./app
	./lib
	./lib/nested
)"
  write_file lib/go.mod 'module example.com/r/lib'
  write_file lib/lib.go 'package lib'
  write_file lib/nested/go.mod 'module example.com/r/lib/nested'
  write_file lib/nested/nested.go 'package nested'
  write_file app/go.mod 'module example.com/r/app'
  write_file app/main.go 'package main'
  commit_all base
  LIB_COMMIT="$(git_in rev-parse HEAD)"
  pin "$(pseudo_version "${LIB_COMMIT}")"
  commit_all 'pin lib'
}

# parked_setup: npm workspaces js-components/{base,auth,privacy} and app,
# auth and privacy parked; auth depends on base and on privacy, which a
# parked package may. Nothing outside them depends on one yet.
parked_setup() {
  REPO="$(mktemp -d)"
  export LINT_REPO="${REPO}"
  git_in init -q -b main
  write_file package.json '{"workspaces": ["js-components/*", "app"]}'
  write_file js-components/parked.txt '# parked: see why

js-components/auth
js-components/privacy  # trailing comment'
  write_file js-components/base/package.json '{"name": "@r/base"}'
  write_file js-components/base/src/base.ts 'export const base = 1;'
  write_file js-components/auth/package.json '{"name": "@r/auth", "dependencies": {"@r/base": "*", "@r/privacy": "*"}}'
  write_file js-components/auth/src/auth.ts 'import { consent } from "@r/privacy";
import { base } from "../../base/src/base";
export const auth = consent + base;'
  write_file js-components/privacy/package.json '{"name": "@r/privacy"}'
  write_file js-components/privacy/src/index.ts 'export const consent = 1;'
  write_file app/package.json '{"name": "@r/app", "dependencies": {"@r/base": "*"}}'
  write_file app/src/main.ts '// Not @r/auth yet: see "@r/auth" in the docs.
import { base } from "@r/base";
export const main = base;'
  commit_all base
}

scratch_cleanup() { rm -rf "${REPO}"; }
