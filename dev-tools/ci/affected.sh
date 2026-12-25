#!/usr/bin/env bash
# Which projects a change affects, so CI runs only their jobs.
#
#   dev-tools/ci/affected.sh [--base=REV | --merge | --before=REV] [--head=REV] [--json] [PROJECT...]
#   dev-tools/ci/affected.sh [--base=REV | --merge] [--head=REV] [--json] --macos PROJECT@JOB...
#   dev-tools/ci/affected.sh [--base=REV | --merge] [--head=REV] --codeql
#
# Prints the PROJECTs (directories from the repo root) the diff from --base
# to --head affects, one a line, or as a JSON array with --json. With no
# PROJECT it picks from every project it knows: the go.work modules, the npm
# workspaces and dev-tools/lint/projects.txt. --codeql prints instead the
# CodeQL languages to analyse, as a JSON array.
#
# --head defaults to HEAD, --base to HEAD's merge-base with origin/main or
# main. --merge is for a pull request's run, which checks out GitHub's merge
# of the branch into its base: the base is the merge's first parent.
# --before is for a push's run on main: the base is the commit main was at
# before the push, so each merge tests what it changed, on top of the ones
# before it, as its pull request did (CI runs everything nightly too). A
# project is affected when a changed file is in it, or in anything it
# depends on, transitively:
#   - the in-repo Go modules its go.mod requires
#   - the npm workspaces its package.json depends on
#   - the paths its Dockerfiles COPY from the repo root
#   - the paths its shell scripts reach with ../ (test.sh's linters)
#   - REPO_WIDE below: suites that check the whole repo
# Markdown in a project counts as the project's: a test may read it, and
# slop-review's personas are Markdown.
#
# --macos picks the PROJECTs whose macOS job, JOB in macos.yml, should run on
# a pull request that asks for them. GitHub is short of macOS machines, so the
# SHARED paths below, which run everything, don't: a job runs for
# MACOS_SHARED, for its own definition in macos.yml, and for what its project
# depends on, MACOS_NEEDS included. What that misses still runs on main.
#
# When in doubt, everything runs: every PROJECT (every project) is printed
# when GITHUB_EVENT_NAME is set to anything but pull_request (a schedule,
# workflow_dispatch, a push given no --before), when there is no base (or, with
# --merge, --head is not a merge, so its parent isn't the base), when the diff
# is empty, when a SHARED path (with --macos, MACOS_SHARED) changed, or when anything here fails. With
# no PROJECT there is no list to fall back on, so a failure to read the
# projects is an error; CI always names its projects.
#
# Environment:
#   AFFECTED_ROOT  the repo to read (default this script's); the specs point
#                  it at a scratch repo
set -euo pipefail
export LC_ALL=C
# shellcheck source=SCRIPTDIR/../require_bash.sh
. "$(dirname "${BASH_SOURCE[0]}")/../require_bash.sh"
shopt -s inherit_errexit

ROOT="$(cd "${AFFECTED_ROOT:-$(dirname "${BASH_SOURCE[0]}")/../..}" && pwd)"
# --before's revision: a push event compares with it instead of running
# everything.
BEFORE=""

# What every suite builds on, or what decides what runs: a change here runs
# everything. Any other file at the root is shared too, but for the docs
# (ROOT_DOCS).
SHARED=(.github go.work go.work.sum package.json package-lock.json dev-tools bats)
ROOT_DOCS=('*.md' LICENSE)

# Suites that check the whole repo, not just what they depend on: "<project>
# <path or pattern>...". A pattern's * matches across directories.
REPO_WIDE=(
  # dev-tools/lint/lint.bats: every Python file is in a ruff project, and
  # each project's test.sh runs its linter. reap/no_pid_names.bats and
  # reap_label.bats read every .bats file.
  "dev-tools *.py */test.sh */native_test.sh *.bats"
  # dev-tools/quality/spec/every_project_spec.sh: every project has a
  # quality.sh, but for those pending.txt lists.
  "dev-tools/quality */quality.sh"
  # slop-bot/web-kanban/src/markdown.test.ts reads the shared hostile-input
  # corpus in js-components/ui and pins the theme key in
  # slop-bot/web-console/src/theme.ts; neither is a package dependency.
  "slop-bot/web-kanban js-components/ui/src/markdown_view/hostile_inputs.json slop-bot/web-console/src/theme.ts"
)

# --macos's SHARED: what every macOS job builds on. The settings above macos.yml's
# jobs are too (macos_markers).
MACOS_SHARED=(.github/actions go.work go.work.sum)

# --macos: what the macOS jobs use that SHARED otherwise covers, as
# "<project or script> <path>...". A project's ../ references are followed
# already, so go.sh and bats/run.sh list only what they read themselves.
# NPM_BATS stands for the locked bats packages: a job that installs npm
# packages only for bats shouldn't run for every other bump.
NPM_BATS=npm:bats
MACOS_NEEDS=(
  "dev-tools/lint/go.sh dev-tools/lint/lib.sh dev-tools/lint/ratchet.sh dev-tools/lint/revive.toml dev-tools/lint/go.mod dev-tools/lint/go.sum dev-tools/require_bash.sh"
  # test_go (dev-tools/test_lib.sh) runs go.sh for every Go test.sh.
  "dev-tools/test_lib.sh dev-tools/lint/go.sh"
  "bats/run.sh bats ${NPM_BATS}"
  # The quality paths are go.sh's deadcode filter, for a project with a deadcode/.
  "slop-review bats/run.sh dev-tools/quality/go.mod dev-tools/quality/go.sum dev-tools/quality/cmd/testsupport dev-tools/quality/internal/testsupport"
  "slop-bot package.json package-lock.json"
  "dev-tools/quality dev-tools/require_bash.sh dev-tools/lint/projects.txt"
  "dev-tools bats package.json package-lock.json stylelint.config.mjs"
)
MACOS_YML=.github/workflows/macos.yml

# CodeQL's Go extractor reads only Go and the module files; the JavaScript
# one reads JS and TS, and HTML, JSON and YAML besides, so it is skipped only
# for files it never reads (Go, Python, shell, SQL, Markdown, plain text) and the
# testdata codeql.yml's config ignores.
CODEQL_GO=('*.go' go.mod '*/go.mod' go.sum '*/go.sum' go.work go.work.sum)
CODEQL_NOT_JS=("${CODEQL_GO[@]}" '*.py' '*.sh' '*.bash' '*.bats' '*.sql' '*.md' '*.txt' LICENSE 'testdata/*' '*/testdata/*')

usage() {
  echo "usage: affected.sh [--base=REV | --merge | --before=REV] [--head=REV] [--json] [PROJECT... | --macos PROJECT@JOB...] | [--base=REV | --merge] [--head=REV] --codeql" >&2
  exit 2
}

# DEPS[dir]: what dir, and anything under it, depends on, space separated.
declare -A DEPS=()
UNIVERSE=()
# With --macos, each project's macOS job. Empty otherwise.
declare -A MACOS_JOB=()

# capture ARRAY CMD...: CMD's output, a line an element, into ARRAY. Unlike
# mapfile from a process substitution, it fails when CMD does.
capture() {
  local -n _lines="$1"
  shift
  local _out
  _out="$("$@")"
  _lines=()
  [[ -z "${_out}" ]] || mapfile -t _lines <<< "${_out}"
}

add_dep() { # add_dep DIR ENTRY...
  local dir="$1"
  shift
  DEPS["${dir}"]="${DEPS["${dir}"]:-}${DEPS["${dir}"]:+ }$*"
}

# resolve DIR REL: REL from DIR, as a path from the root. Fails when it
# leaves the repo, or is the root itself.
resolve() {
  local part
  local -a parts out=()
  IFS=/ read -ra parts <<< "$1/$2"
  for part in "${parts[@]}"; do
    case "${part}" in
      '' | .) ;;
      ..)
        ((${#out[@]})) || return 1
        unset 'out[-1]'
        ;;
      *) out+=("${part}") ;;
    esac
  done
  ((${#out[@]})) || return 1
  local IFS=/
  echo "${out[*]}"
}

load_go() {
  [[ -f "${ROOT}/go.work" ]] || return 0
  local dir mod
  local -a dirs
  local -A mod_dir=()
  capture dirs sed -nE 's#^[[:space:]]*(use[[:space:]]+)?\./([^[:space:]]+)[[:space:]]*$#\2#p' "${ROOT}/go.work"
  if ((! ${#dirs[@]})); then
    echo "affected.sh: go.work names no modules" >&2
    return 1
  fi
  for dir in "${dirs[@]}"; do
    dir="${dir%/}"
    mod="$(sed -nE 's/^module[[:space:]]+([^[:space:]]+).*/\1/p' "${ROOT}/${dir}/go.mod")"
    [[ -n "${mod}" ]] || {
      echo "affected.sh: ${dir}/go.mod names no module" >&2
      return 1
    }
    mod_dir["${mod}"]="${dir}"
    UNIVERSE+=("${dir}")
  done
  local -a requires
  for dir in "${dirs[@]}"; do
    dir="${dir%/}"
    # Both forms: `require x v1` and the require ( ... ) block.
    # shellcheck disable=SC2016 # awk's fields, not the shell's
    capture requires awk '
      /^require[[:space:]]*\(/ { block = 1; next }
      block && /^[[:space:]]*\)/ { block = 0; next }
      block && NF { print $1 }
      /^require[[:space:]]+[^(]/ { print $2 }
    ' "${ROOT}/${dir}/go.mod"
    for mod in "${requires[@]}"; do
      [[ -z "${mod_dir["${mod}"]:-}" || "${mod_dir["${mod}"]}" == "${dir}" ]] || add_dep "${dir}" "${mod_dir["${mod}"]}"
    done
  done
}

load_npm() {
  [[ -f "${ROOT}/package.json" ]] || return 0
  local pattern dir name
  local -a patterns dirs=() names
  local -A name_dir=()
  capture patterns jq -r '(.workspaces // []) | if type == "object" then (.packages // []) else . end | .[]' "${ROOT}/package.json"
  for pattern in "${patterns[@]}"; do
    # A pattern may be a glob (js-components/*); unquoted to expand it.
    # shellcheck disable=SC2206
    local -a matches=("${ROOT}"/${pattern%/})
    for dir in "${matches[@]}"; do
      [[ -f "${dir}/package.json" ]] || continue
      dir="${dir#"${ROOT}/"}"
      name="$(jq -r '.name // empty' "${ROOT}/${dir}/package.json")"
      [[ -z "${name}" ]] || name_dir["${name}"]="${dir}"
      dirs+=("${dir}")
      UNIVERSE+=("${dir}")
    done
  done
  for dir in "${dirs[@]}"; do
    capture names jq -r '[.dependencies, .devDependencies, .peerDependencies, .optionalDependencies] | map(select(.) | keys[]) | .[]' "${ROOT}/${dir}/package.json"
    for name in "${names[@]}"; do
      [[ -z "${name_dir["${name}"]:-}" || "${name_dir["${name}"]}" == "${dir}" ]] || add_dep "${dir}" "${name_dir["${name}"]}"
    done
  done
}

load_registry() {
  local file="${ROOT}/dev-tools/lint/projects.txt"
  [[ -f "${file}" ]] || return 0
  local -a dirs
  # shellcheck disable=SC2016 # awk's fields, not the shell's
  capture dirs awk '$1 !~ /^#/ && NF == 2 { print $2 }' "${file}"
  UNIVERSE+=("${dirs[@]}")
}

# A Dockerfile's COPY sources, when it builds from the repo root: what CI's
# test.sh images do. One that builds from its own directory copies
# only from there, which is in its project already. Told apart by the
# sources: from the root, at least one is a path into a directory that
# exists there.
load_dockerfiles() {
  local file dir src
  local -a files srcs
  capture files git -C "${ROOT}" ls-files ':(glob)**/Dockerfile*' ':!:**/*.dockerignore'
  for file in "${files[@]}"; do
    dir="$(dirname "${file}")"
    # shellcheck disable=SC2016 # awk's fields, not the shell's
    capture srcs awk '
      toupper($1) == "COPY" || toupper($1) == "ADD" {
        n = 0
        for (i = 2; i <= NF; i++) {
          if ($i ~ /^--from/) { n = 0; break }
          if ($i ~ /^--/) continue
          gsub(/[][",]/, "", $i)
          if ($i != "") args[++n] = $i
        }
        for (i = 1; i < n; i++) print args[i]
      }
    ' "${ROOT}/${file}"
    local from_root=""
    for src in "${srcs[@]}"; do
      src="${src#./}"
      [[ "${src}" != */* || ! -e "${ROOT}/${src%/}" ]] || from_root=1
    done
    [[ -n "${from_root}" ]] || continue
    for src in "${srcs[@]}"; do
      src="${src#./}"
      src="${src%/}"
      # A variable or the whole context: anything.
      if [[ "${src}" == *'$'* || -z "${src}" || "${src}" == . ]]; then src='*'; fi
      add_dep "${dir}" "${src}"
    done
  done
}

script_refs() { # each tracked script's ../ paths, as "<script>:<match>"
  local -a scripts
  capture scripts git -C "${ROOT}" ls-files '*.sh' ':!:*_spec.sh'
  ((${#scripts[@]})) || return 0
  # grep exits 1 when a script has none.
  (cd "${ROOT}" && grep -oHE "(^|[[:space:]\"'=(])(\.\./)+[A-Za-z0-9_.][A-Za-z0-9_./-]*" "${scripts[@]}") || (($? == 1))
}

load_scripts() {
  local line file ref target
  local -a refs
  capture refs script_refs
  for line in "${refs[@]}"; do
    file="${line%%:*}"
    ref="${line#*:}"
    ref="${ref#[[:space:]\"\'=(]}"
    target="$(resolve "$(dirname "${file}")" "${ref}")" || continue
    [[ -e "${ROOT}/${target}" ]] || continue
    add_dep "$(dirname "${file}")" "${target}"
  done
}

load_repo_wide() {
  local line
  local -a words lines=("${REPO_WIDE[@]}")
  ((! ${#MACOS_JOB[@]})) || lines+=("${MACOS_NEEDS[@]}")
  for line in "${lines[@]}"; do
    read -ra words <<< "${line}"
    add_dep "${words[0]}" "${words[@]:1}"
    UNIVERSE+=("${words[0]}")
  done
}

load() {
  command -v jq > /dev/null || {
    echo "affected.sh: needs jq" >&2
    return 1
  }
  load_go
  load_npm
  load_registry
  load_dockerfiles
  load_scripts
  load_repo_wide
}

# under FILE ENTRY: whether FILE is ENTRY, under it, or matches it as a pattern.
under() {
  # shellcheck disable=SC2053 # ENTRY is a pattern
  [[ "$1" == $2 || "$1" == $2/* ]]
}

# closure PROJECT: the project and everything it depends on, one a line.
closure() {
  local -a queue=("$1")
  local -A seen=(["$1"]=1)
  local entry key dep i=0
  local -a deps
  while ((i < ${#queue[@]})); do
    entry="${queue[i++]}"
    for key in "${!DEPS[@]}"; do
      [[ "${key}" == "${entry}" || "${key}" == "${entry}"/* ]] || continue
      # read, not word splitting: a pattern must not glob here.
      read -ra deps <<< "${DEPS["${key}"]}"
      for dep in "${deps[@]}"; do
        [[ -n "${seen["${dep}"]:-}" ]] && continue
        seen["${dep}"]=1
        queue+=("${dep}")
      done
    done
  done
  printf '%s\n' "${queue[@]}"
}

# shared FILE: whether a change to FILE runs everything.
shared() {
  local entry
  for entry in "${SHARED[@]}"; do
    under "$1" "${entry}" && return 0
  done
  ((! ${#MACOS_JOB[@]})) || return 1
  [[ "$1" == */* ]] && return 1
  for entry in "${ROOT_DOCS[@]}"; do
    # shellcheck disable=SC2053 # a pattern
    [[ "$1" == ${entry} ]] && return 1
  done
  return 0
}

matches_any() { # matches_any FILE PATTERN...
  local file="$1" pattern
  shift
  for pattern in "$@"; do
    # shellcheck disable=SC2053 # a pattern
    [[ "${file}" == ${pattern} ]] && return 0
  done
  return 1
}

# macos_job REV JOB: JOB's definition in REV's macos.yml, or with JOB empty,
# everything outside the jobs. Without comments or blank lines.
macos_job() {
  local yml
  yml="$(git -C "${ROOT}" show "$1:${MACOS_YML}")"
  # shellcheck disable=SC2016 # awk's fields, not the shell's
  awk -v want="$2" '
    /^[[:space:]]*(#|$)/ { next }
    /^[^[:space:]]/ { in_jobs = /^jobs:/; job = "" }
    in_jobs && /^  [A-Za-z0-9_-]+:/ { job = $1; sub(/:.*/, "", job) }
    in_jobs && job == "" { next }
    job == want
  ' <<< "${yml}"
}

# locked_bats REV: the lockfile's entries for bats and its libraries.
locked_bats() {
  local lock
  lock="$(git -C "${ROOT}" show "$1:package-lock.json")"
  jq -S '(.packages // {}) | with_entries(select(.key | test("^node_modules/bats(-[a-z]+)?$")))' <<< "${lock}"
}

# macos_markers BASE HEAD FILE...: what changed inside the changed FILEs that
# the macOS jobs share: job:<JOB> for a job's definition, NPM_BATS, or
# EVERYTHING for macos.yml's settings outside the jobs.
macos_markers() {
  local base="$1" head="$2" file job was now
  shift 2
  for file in "$@"; do
    case "${file}" in
      "${MACOS_YML}")
        was="$(macos_job "${base}" "")"
        now="$(macos_job "${head}" "")"
        if [[ "${was}" != "${now}" ]]; then
          echo "affected.sh: ${file}'s settings outside its jobs changed: everything" >&2
          echo EVERYTHING
          return
        fi
        for job in "${MACOS_JOB[@]}"; do
          was="$(macos_job "${base}" "${job}")"
          now="$(macos_job "${head}" "${job}")"
          [[ -n "${now}" ]] || {
            echo "affected.sh: ${MACOS_YML} has no job ${job}" >&2
            return 1
          }
          [[ "${was}" == "${now}" ]] || echo "job:${job}"
        done
        ;;
      package-lock.json)
        was="$(locked_bats "${base}")"
        now="$(locked_bats "${head}")"
        [[ "${was}" == "${now}" ]] || echo "${NPM_BATS}"
        ;;
    esac
  done
}

# changed BASE HEAD: the changed files, both sides of a rename. Prints
# EVERYTHING, and why on stderr, when everything should run. BASE is a
# revision, empty for the merge-base with main, or MERGE for HEAD's first
# parent. With --macos, macos_markers' lines too.
changed() {
  local base="$1" head="$2" ref mb
  if [[ -n "${GITHUB_EVENT_NAME:-}" && "${GITHUB_EVENT_NAME}" != pull_request ]] &&
    [[ "${GITHUB_EVENT_NAME}" != push || -z "${BEFORE}" ]]; then
    echo "affected.sh: a ${GITHUB_EVENT_NAME} run, not a pull request's: everything" >&2
    echo EVERYTHING
    return
  fi
  if [[ "${base}" == MERGE ]]; then
    # A one-parent head would be a commit of the branch, and its parent
    # only the one before, not the base.
    if ! git -C "${ROOT}" rev-parse -q --verify "${head}^2^{commit}" > /dev/null; then
      echo "affected.sh: ${head} is not a merge: everything" >&2
      echo EVERYTHING
      return
    fi
    base="${head}^1"
  elif [[ -z "${base}" ]]; then
    for ref in origin/main main; do
      git -C "${ROOT}" rev-parse -q --verify "${ref}^{commit}" > /dev/null || continue
      mb="$(git -C "${ROOT}" merge-base "${head}" "${ref}")" || continue
      base="${mb}"
      break
    done
  fi
  if [[ -z "${base}" ]] || ! git -C "${ROOT}" rev-parse -q --verify "${base}^{commit}" > /dev/null; then
    echo "affected.sh: no base to compare with: everything" >&2
    echo EVERYTHING
    return
  fi
  local -a files
  capture files git -C "${ROOT}" diff --name-only --no-renames "${base}" "${head}" --
  if ((! ${#files[@]})); then
    echo "affected.sh: no changed files: everything" >&2
    echo EVERYTHING
    return
  fi
  local file
  for file in "${files[@]}"; do
    if shared "${file}"; then
      echo "affected.sh: ${file} is shared: everything" >&2
      echo EVERYTHING
      return
    fi
  done
  if ((${#MACOS_JOB[@]})); then
    local -a markers
    capture markers macos_markers "${base}" "${head}" "${files[@]}"
    if [[ "${markers[0]:-}" == EVERYTHING ]]; then
      echo EVERYTHING
      return
    fi
    files+=("${markers[@]}")
  fi
  printf '%s\n' "${files[@]}"
}

# affected BASE HEAD PROJECT...: the affected PROJECTs, or EVERYTHING.
affected() {
  local base="$1" head="$2"
  shift 2
  local -a files
  capture files changed "${base}" "${head}"
  if [[ "${files[0]:-}" == EVERYTHING ]]; then
    echo EVERYTHING
    return
  fi
  load
  local project entry file
  local -a entries
  for project in "$@"; do
    capture entries closure "${project}"
    # Only its own job: another project's isn't a dependency.
    [[ -z "${MACOS_JOB["${project}"]:-}" ]] || entries+=("job:${MACOS_JOB["${project}"]}")
    for file in "${files[@]}"; do
      for entry in "${entries[@]}"; do
        if under "${file}" "${entry}"; then
          echo "${project}"
          continue 3
        fi
      done
    done
  done
}

codeql() { # codeql BASE HEAD: the languages, a line each, or EVERYTHING
  local -a files
  capture files changed "$1" "$2"
  if [[ "${files[0]:-}" == EVERYTHING ]]; then
    echo EVERYTHING
    return
  fi
  local file go="" js=""
  for file in "${files[@]}"; do
    matches_any "${file}" "${CODEQL_GO[@]}" && go=go
    matches_any "${file}" "${CODEQL_NOT_JS[@]}" || js=javascript-typescript
  done
  [[ -z "${go}" ]] || echo "${go}"
  [[ -z "${js}" ]] || echo "${js}"
}

emit() { # emit JSON ITEM...: the items a line each, or as a JSON array
  local json="$1" item sep=""
  shift
  if [[ -z "${json}" ]]; then
    (($# == 0)) || printf '%s\n' "$@"
    return
  fi
  printf '['
  for item in "$@"; do
    printf '%s"%s"' "${sep}" "${item}"
    sep=,
  done
  printf ']\n'
}

main() {
  local base="" head=HEAD json="" mode=projects project
  local -a projects=()
  while (($#)); do
    case "$1" in
      --base=*)
        base="${1#*=}"
        # Not a revision: MERGE is --merge's marker.
        [[ -n "${base}" && "${base}" != MERGE ]] || usage
        ;;
      --merge) base=MERGE ;;
      --before=*)
        base="${1#*=}"
        BEFORE="${base}"
        [[ -n "${base}" && "${base}" != MERGE ]] || usage
        ;;
      --head=*) head="${1#*=}" ;;
      --json) json=1 ;;
      --codeql) mode=codeql ;;
      --macos) mode=macos ;;
      -*) usage ;;
      *)
        # Names go into JSON and job conditions unescaped.
        [[ "$1" =~ ^[A-Za-z0-9_./-]+(@[A-Za-z0-9_-]+)?$ ]] || usage
        projects+=("${1%/}")
        ;;
    esac
    shift
  done
  case "${mode}" in
    codeql) ((! ${#projects[@]})) || usage ;;
    macos)
      ((${#projects[@]})) || usage
      for project in "${projects[@]}"; do
        [[ "${project}" == *@* ]] || usage
        MACOS_JOB["${project%@*}"]="${project##*@}"
      done
      projects=("${projects[@]%@*}")
      SHARED=("${MACOS_SHARED[@]}")
      ;;
    *) [[ "${projects[*]}" != *@* ]] || usage ;;
  esac

  if [[ "${mode}" == codeql ]]; then
    json=1
    projects=(go javascript-typescript)
  elif ((! ${#projects[@]})); then
    load
    capture projects sort -u < <(printf '%s\n' "${UNIVERSE[@]}")
  fi

  # In a subshell, so a failure anywhere in it is caught here, as "run
  # everything", rather than ending the script with nothing printed.
  local out status=0
  set +e
  out="$(
    set -e
    if [[ "${mode}" == codeql ]]; then codeql "${base}" "${head}"; else affected "${base}" "${head}" "${projects[@]}"; fi
  )"
  status=$?
  set -e
  if ((status)); then
    echo "affected.sh: failed (${status}): everything" >&2
    out=EVERYTHING
  fi

  local -a result=()
  if [[ "${out}" == EVERYTHING ]]; then
    result=("${projects[@]}")
  elif [[ -n "${out}" ]]; then
    mapfile -t result <<< "${out}"
  fi
  emit "${json}" "${result[@]}"
}

main "$@"
