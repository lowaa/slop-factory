#!/usr/bin/env bash
# Shared library for mutation.sh; see dev-tools/mutation/README.md.
#
# Environment:
#   MUTATION_REPORT_DIR           where --report writes, a directory per project
#                                 (default <repo>/mutation-reports)
#   MUTATION_TIMEOUT_COEFFICIENT  gremlins' per-mutant timeout, as a multiple of
#                                 the package's own test time (default 10), and
#                                 never under a minute
#   MUTATION_PACKAGE_TIMEOUT      wall-clock seconds one package may take
#                                 (default 7200); a longer run is an error
#   MUTATION_TEST_MEMORY          the memory one mutant's build and tests may take
#                                 (default 2G; 0 for no limit)
#   MUTATION_WORKERS              mutants tested in parallel (default min(4, cores))
#   MUTATION_BIN                  a mutation CLI to run instead of building this one
#   MUTATION_GREMLINS_BIN         a gremlins to run instead of building the pinned one

MUTATION_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/../require_bash.sh
. "${MUTATION_LIB_DIR}/../require_bash.sh"
MUTATION_ROOT="$(cd "${MUTATION_LIB_DIR}/../.." && pwd)"
# shellcheck source=SCRIPTDIR/session_lib.sh
. "${MUTATION_LIB_DIR}/session_lib.sh"

mutation_usage() {
  cat >&2 << 'EOF'
usage: mutation.sh <project-dir> [--prune | --rebaseline | --report] [--packages=PATTERN[,PATTERN]] [--from=DIR]
       mutation.sh <project-dir> --plan [--packages=PATTERN[,PATTERN]]
       mutation.sh <project-dir> --measure=I/N --packages=PACKAGE
  (default)       check: fail when a package's score falls beyond the tolerance
  --prune         tighten the baseline where a score improved; never loosens
  --rebaseline    record the current scores (deliberate); keeps packages not run
  --report        write the full reports to $MUTATION_REPORT_DIR; never fails
  --packages=...  package patterns relative to the project (./internal/state,
                  ./internal/agents/...); default: mutation_baseline/packages.txt
  --plan          print the shares to measure, as a JSON array
  --measure=I/N   measure share I of N of one package into $MUTATION_REPORT_DIR,
                  comparing nothing
  --from=DIR      take the results from the shares measured into DIR, running
                  no mutant; a missing share is an error
EOF
}

# mutation_abs PATH: PATH made absolute against the current directory.
mutation_abs() {
  case "$1" in
    /*) echo "$1" ;;
    *) echo "${PWD}/$1" ;;
  esac
}

# mutation_parse_args ARGS...: sets MUTATION_PROJECT, MUTATION_MODE (check,
# prune, rebaseline, report, plan or measure), MUTATION_PACKAGES (the
# --packages value, empty for the project's list), MUTATION_SHARE (--measure's
# I/N) and MUTATION_FROM (--from's directory). Returns 2 on a usage error.
mutation_parse_args() {
  MUTATION_PROJECT="" MUTATION_MODE=check MUTATION_PACKAGES="" MUTATION_SHARE="" MUTATION_FROM=""
  local modes=0
  while (($#)); do
    case "$1" in
      --prune | --rebaseline | --report | --plan)
        MUTATION_MODE="${1#--}"
        modes=$((modes + 1))
        ;;
      --measure=?*)
        MUTATION_MODE=measure MUTATION_SHARE="${1#--measure=}"
        modes=$((modes + 1))
        ;;
      --packages=?*) MUTATION_PACKAGES="${1#--packages=}" ;;
      --from=?*) MUTATION_FROM="$(mutation_abs "${1#--from=}")" ;;
      -h | --help)
        mutation_usage
        return 2
        ;;
      -*)
        echo "mutation.sh: unknown argument '$1'" >&2
        mutation_usage
        return 2
        ;;
      *)
        [[ -z "${MUTATION_PROJECT}" ]] || {
          echo "mutation.sh: one project directory only, got '${MUTATION_PROJECT}' and '$1'" >&2
          return 2
        }
        MUTATION_PROJECT="$1"
        ;;
    esac
    shift
  done
  [[ -n "${MUTATION_PROJECT}" ]] || {
    echo "mutation.sh: a project directory is required" >&2
    mutation_usage
    return 2
  }
  ((modes <= 1)) || {
    echo "mutation.sh: --prune, --rebaseline, --report, --plan and --measure are exclusive" >&2
    return 2
  }
  [[ -z "${MUTATION_FROM}" || ! "${MUTATION_MODE}" =~ ^(plan|measure)$ ]] || {
    echo "mutation.sh: --from has nothing to give --${MUTATION_MODE}" >&2
    return 2
  }
}

# mutation_patterns PROJECT_ABS: the package patterns to run, one a line:
# --packages, else the project's mutation_baseline/packages.txt (comments and
# blank lines dropped).
mutation_patterns() {
  if [[ -n "${MUTATION_PACKAGES}" ]]; then
    tr ',' '\n' <<< "${MUTATION_PACKAGES}"
    return
  fi
  local list="$1/mutation_baseline/packages.txt"
  [[ -f "${list}" ]] || {
    echo "mutation.sh: no --packages, and no ${list}" >&2
    return 2
  }
  sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' "${list}"
}

# mutation_env PROJECT_ABS: export the project's mutation_baseline/env, one
# KEY=VALUE a line (comments and blank lines dropped), so a test switch a
# package's score rests on is on in every run: local, CI, and the --prune
# the check suggests. Absent, nothing is set. Any other line is an error.
mutation_env() {
  local file="$1/mutation_baseline/env" line
  [[ -f "${file}" ]] || return 0
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="$(sed -e 's/#.*//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' <<< "${line}")"
    [[ -n "${line}" ]] || continue
    [[ "${line}" =~ ^[A-Za-z_][A-Za-z0-9_]*=[^[:space:]]*$ ]] || {
      echo "mutation.sh: ${file}: not KEY=VALUE: ${line}" >&2
      return 2
    }
    export "${line?}"
  done < "${file}"
}

# mutation_expand PATTERN...: the packages the patterns name, as
# ./<dir relative to the module> lines, sorted and unique. Run in the
# project. A pattern that matches nothing is an error: a typo would
# otherwise quietly measure less.
mutation_expand() {
  local root name dir p listed all=""
  root="$(dirname "$(go env GOMOD)")" || return 2
  for p in "$@"; do
    listed="$(go list -f '{{.Name}} {{.Dir}}' "${p}" 2> /dev/null)" || listed=""
    [[ -n "${listed}" ]] || {
      echo "mutation.sh: '${p}' matches no package" >&2
      return 2
    }
    while read -r name dir; do
      if [[ "$(basename "${dir}")" != "${name}" ]]; then
        if [[ "${p}" == *... ]]; then
          echo "mutation.sh: skipping ${dir#"${root}"}: its directory is not named for package ${name}" >&2
          continue
        fi
        echo "mutation.sh: ${p}: the directory is not named for package ${name}" >&2
        return 2
      fi
      all+=".${dir#"${root}"}"$'\n'
    done <<< "${listed}"
  done
  printf '%s' "${all}" | sort -u
}

# mutation_shares PROJECT_ABS PKG: how many shares PKG is measured in, from the
# project's mutation_baseline/shares.txt ("<package> <count>" lines); 1 when
# it isn't listed.
mutation_shares() {
  local file="$1/mutation_baseline/shares.txt" pkg n extra
  if [[ -f "${file}" ]]; then
    while read -r pkg n extra; do
      [[ "${pkg}" == "$2" ]] || continue
      [[ "${n}" =~ ^[1-9][0-9]?$ && -z "${extra}" ]] || {
        echo "mutation.sh: ${file}: not a count of shares: ${pkg} ${n} ${extra}" >&2
        return 2
      }
      echo "${n}"
      return
    done < <(sed -e 's/#.*//' "${file}")
  fi
  echo 1
}

# mutation_plan PROJECT_ABS PKG...: the shares to measure, a JSON array of
# {project, package, share} on one line: CI's job matrix.
mutation_plan() {
  local project="$1" pkg n i sep=""
  shift
  printf '['
  for pkg in "$@"; do
    n="$(mutation_shares "${project}" "${pkg}")" || return
    for ((i = 1; i <= n; i++)); do
      printf '%s{"project":"%s","package":"%s","share":"%s/%s"}' "${sep}" "$(mutation_rel "${project}")" "${pkg}" "${i}" "${n}"
      sep=,
    done
  done
  printf ']\n'
}

# mutation_share_name PKG I/N: the base name of that share's files.
mutation_share_name() {
  local pkg="${1#./}"
  [[ "${pkg}" != . ]] || pkg=root
  echo "${pkg//\//__}.${2/\//-of-}"
}

# mutation_collect DIR PROJECT_ABS PKG...: sets results to the --result
# arguments for each PKG whose every share is in DIR, and failed to the shares
# that aren't. A package missing one has no score: the rest of it would pass
# for the whole.
mutation_collect() {
  local dir="$1/measured" project="$2" pkg n i file found missing
  shift 2
  for pkg in "$@"; do
    n="$(mutation_shares "${project}" "${pkg}")" || return
    found=() missing=0
    for ((i = 1; i <= n; i++)); do
      file="${dir}/$(mutation_share_name "${pkg}" "${i}/${n}").json"
      if [[ -s "${file}" ]]; then
        found+=(--result "${pkg}=${file}")
      else
        failed+=("${pkg} (share ${i}/${n})")
        missing=1
      fi
    done
    ((missing)) || results+=("${found[@]}")
  done
}

# mutation_workers: how many mutants to test at once. Each worker builds and
# runs the package's tests, so more than four mostly adds contention, and
# contention turns into spurious timeouts.
mutation_workers() {
  if [[ -n "${MUTATION_WORKERS:-}" ]]; then
    echo "${MUTATION_WORKERS}"
    return
  fi
  local n
  n="$(getconf _NPROCESSORS_ONLN 2> /dev/null || echo 2)"
  echo $((n < 4 ? n : 4))
}

# How long gremlins gets, after the cap's SIGTERM, to stop the mutants in
# flight before SIGKILL.
MUTATION_KILL_GRACE=30

# mutation_cap SECONDS: the timeout(1) command line (one word a line) that
# caps a command at SECONDS, then kills it MUTATION_KILL_GRACE later. macOS
# has no timeout(1) unless coreutils is installed; the run is then uncapped,
# with a note, rather than refused, and this prints nothing.
mutation_cap() {
  local t
  for t in timeout gtimeout; do
    if command -v "${t}" > /dev/null; then
      printf '%s\n' "${t}" -k "${MUTATION_KILL_GRACE}" "$1"
      return
    fi
  done
  echo "mutation.sh: no timeout(1): the $1s cap on a package is not enforced" >&2
}

# mutation_now_us: the wall clock in microseconds. EPOCHREALTIME's separator
# follows the locale.
mutation_now_us() {
  echo "${EPOCHREALTIME/[.,]/}"
}

# mutation_build NAME DIR PACKAGE: builds PACKAGE of this module into DIR
# and prints the path. GOWORK=off builds against this module's own go.sum,
# so the workspace's other modules can't move the pinned tool's dependencies.
mutation_build() {
  (cd "${MUTATION_LIB_DIR}" && GOWORK=off go build -o "$2/$1" "$3") >&2 || {
    echo "mutation.sh: building $1 failed" >&2
    return 1
  }
  echo "$2/$1"
}

# Every mutator by name, so a gremlins upgrade that changes its defaults
# can't move the baselines. The ones that are off are off by choice:
# turning one on is a change to every score, made on its own.
MUTATION_MUTATORS=(--arithmetic-base=true --conditionals-boundary=true
  --conditionals-negation=true --increment-decrement=true
  --invert-negatives=true --invert-assignments=true --invert-bitwise=false
  --invert-bwassign=true --invert-logical=true --invert-loopctrl=false
  --remove-self-assignments=true)

# mutation_test_time LOG: how long the test binary ran, from the go test
# output in LOG. Gremlins refuses a zero, so a fast package's 0.000s, like a
# package with no tests, is 1ms, which --timeout-min then raises. Output with
# neither is an error: a guess too short would time out the survivors and so
# count them caught.
mutation_test_time() {
  local took
  took="$(sed -nE $'s/^ok  \t[^\t]+\t([0-9.]+s)(\t.*)?$/\\1/p' "$1")"
  if [[ -z "${took}" ]] && ! grep -qE $'^\\?   \t[^\t]+\t\\[no test files\\]|^\t[^\t]+\t\tcoverage: ' "$1"; then
    echo "mutation.sh: no test time in go test's output" >&2
    return 1
  fi
  [[ "${took}" == *[1-9]* ]] || took=1ms
  echo "${took}"
}

# mutation_run_package GREMLINS PKG OUT TMP EXCLUDES: one gremlins run, on PKG
# alone, less the files EXCLUDES matches (none when empty): its tests are the ones that must catch its mutants, so only what
# they reach counts as covered. Run in the project. Returns 124 when the cap cut
# it off.
#
# The coverage run is this script's, not gremlins': gremlins runs the tests
# of the whole directory tree, subpackages too, but tests each mutant
# against the package's own. A line only a subpackage's tests reach would
# count as covered, and its mutants as survivors no test here could kill;
# and a slow subpackage (agentfsm's exploration under slop-bot's
# internal/agents) would run once more for nothing.
#
# Each mutant's timeout comes from the time the test binary ran, not the
# whole go test: gremlins allows for the build on its own, and a cold
# build would stretch every hanging mutant tenfold. --timeout-min is for
# the packages whose tests take milliseconds: a mutant that is only slow on
# a busy machine must not count as caught. --confirm-kills=0: a gremlins
# config in the project could turn it on, and its FLAKY verdict is one the
# score has no rule for.
#
# --test-memory-limit: a mutant can make a loop that allocates without end,
# and one took a 64 GB machine down that way within its timeout.
#
# --test-selection: a mutant runs only the tests that execute its line, or
# the whole suite when the map names none. Gremlins finds them by running
# each test alone first; GREMLINS_CACHE_DIR keeps that map in the scratch
# directory, so a run never rests on an earlier one's. The map takes in the
# subpackages and adds to the coverage, so gremlins gets no --coverpkg: with
# it, a subpackage's tests would count for this package after all. Without
# it, each test's coverage is of its own package.
#
# --exclude-files /: gremlins walks the subdirectories too, and the pattern
# matches paths relative to PKG, so only PKG's own files are mutated. Their
# mutants would be run here for nothing: the summary leaves them to their own
# package's run.
#
# --map-workers: finding each test's lines takes minutes for a package with
# hundreds of tests, and every share of it does so again. Gremlins runs alone
# any test that fails beside others.
#
# GOWORK=off: the module is measured as it builds alone, from its own
# go.mod, whether or not the checkout has a go.work. -count=1: a cached
# coverage run replays without a time to scale from. TMPDIR: what a killed
# test leaves behind (gremlins' own working files, a test's TempDir) goes
# with this script's scratch directory.
mutation_run_package() {
  local gremlins="$1" pkg="$2" out="$3" tmp="$4" log="${3%.json}.log" profile="${3%.json}.cover"
  local exclude=(--exclude-files /)
  [[ -z "$5" ]] || exclude+=(--exclude-files "$5")
  local limit="${MUTATION_PACKAGE_TIMEOUT:-7200}" cap start us left test_time rc=0
  mkdir -p "${tmp}/t"
  local run=(env GOWORK=off "GOFLAGS=${GOFLAGS:+${GOFLAGS} }-count=1" "TMPDIR=${tmp}/t" "GREMLINS_CACHE_DIR=${tmp}/cache")
  mapfile -t cap < <(mutation_cap "${limit}")
  start="$(mutation_now_us)"
  mutation_session "${log}" "${run[@]}" "${cap[@]}" go test -coverpkg "${pkg}" -coverprofile "${profile}" "${pkg}" || rc=$?
  ((rc == 0)) || {
    ((rc == 124 || rc == 137)) || echo "mutation.sh: the tests of ${pkg} failed before any mutant was run" >&2
    return "${rc}"
  }
  test_time="$(mutation_test_time "${log}")" || return 1
  us=$(($(mutation_now_us) - start))
  # The cap is on the package in all: gremlins gets what the coverage run
  # left, in whole seconds, rounded down.
  left=$(((limit * 1000000 - us) / 1000000))
  ((left > 0)) || return 124
  mapfile -t cap < <(mutation_cap "${left}" 2> /dev/null)
  mutation_session "${log}" "${run[@]}" "${cap[@]}" "${gremlins}" unleash \
    --workers "$(mutation_workers)" \
    --timeout-coefficient "${MUTATION_TIMEOUT_COEFFICIENT:-10}" --timeout-min 60s --confirm-kills=0 \
    --test-memory-limit "${MUTATION_TEST_MEMORY:-2G}" \
    "${MUTATION_MUTATORS[@]}" --test-selection --map-workers "$(mutation_workers)" "${exclude[@]}" \
    --coverage-profile "${profile}" --coverage-elapsed "${test_time}" \
    -o "${out}" "${pkg}"
}

# mutation_go PROJECT ARGS...: mutation.sh for a Go module; it exits. Not a
# subshell: a signal to mutation.sh's pid (timeout(1), kill) must reach the
# shell whose traps kill the run's session, and a subshell's parent would
# die of it alone, leaving the run going. Each step checks its own status:
# set -e does nothing in a function called from an `if` or `||`.
mutation_go() {
  mutation_parse_args "$@" || exit
  report_base="$(mutation_abs "${MUTATION_REPORT_DIR:-${MUTATION_ROOT}/mutation-reports}")"
  project="$(cd "${MUTATION_PROJECT}" 2> /dev/null && pwd -P)" || {
    echo "mutation.sh: no project directory '${MUTATION_PROJECT}'" >&2
    exit 2
  }
  [[ -f "${project}/go.mod" ]] || {
    echo "mutation.sh: ${project} has no go.mod" >&2
    exit 2
  }
  cd "${project}" || exit 2
  mutation_env "${project}" || exit
  patterns="$(mutation_patterns "${project}")" || exit
  mapfile -t patterns <<< "${patterns}"
  pkgs="$(mutation_expand "${patterns[@]}")" || exit
  mapfile -t pkgs <<< "${pkgs}"
  if [[ "${MUTATION_MODE}" == plan ]]; then
    mutation_plan "${project}" "${pkgs[@]}" || exit
    exit 0
  fi
  if [[ "${MUTATION_MODE}" == measure ]]; then
    ((${#pkgs[@]} == 1)) || {
      echo "mutation.sh: --measure takes one package, got ${#pkgs[@]}" >&2
      exit 2
    }
    [[ -n "${MUTATION_REPORT_DIR:-}" ]] || {
      echo "mutation.sh: --measure needs MUTATION_REPORT_DIR, where its result goes" >&2
      exit 2
    }
  fi

  tmp="$(mktemp -d)" || exit 2
  trap 'mutation_session_kill; rm -rf "${tmp}"' EXIT
  mutation_session_signals exit
  gremlins="${MUTATION_GREMLINS_BIN:-}"
  [[ -n "${gremlins}" || -n "${MUTATION_FROM}" ]] || gremlins="$(mutation_build gremlins "${tmp}" github.com/go-gremlins/gremlins/cmd/gremlins)" || exit 2
  bin="${MUTATION_BIN:-}"
  [[ -n "${bin}" ]] || bin="$(mutation_build mutation "${tmp}" ./cmd/mutation)" || exit 2

  report_dir=""
  # Set explicitly, MUTATION_REPORT_DIR also gets the report from a check
  # (CI uploads it); otherwise only --report writes one.
  if [[ "${MUTATION_MODE}" == report || -n "${MUTATION_REPORT_DIR:-}" ]]; then
    report_dir="${report_base}/$(mutation_slug "${project}")"
  fi

  results=() failed=()
  if [[ "${MUTATION_MODE}" == measure ]]; then
    mutation_measure "${pkgs[0]}"
    exit
  elif [[ -n "${MUTATION_FROM}" ]]; then
    mutation_collect "${MUTATION_FROM}" "${project}" "${pkgs[@]}" || exit
  else
    mutation_run_all "${pkgs[@]}"
  fi
  mutation_summarize
}

# mutation_measure PKG: runs the share MUTATION_SHARE of PKG, and leaves its
# result in the report directory for --from. With mutation_run_all and
# mutation_summarize, a step of mutation_go, whose variables they share.
mutation_measure() {
  local name excludes
  excludes="$("${bin}" excludes "$1" "${MUTATION_SHARE}")" || return 2
  name="$(mutation_share_name "$1" "${MUTATION_SHARE}")"
  echo "== gremlins $1 (share ${MUTATION_SHARE})" >&2
  mutation_package "${gremlins}" "$1" "${tmp}/${name}.json" "${tmp}" "${report_dir}" "${excludes}" || {
    echo "mutation.sh: not measured: $1 (share ${MUTATION_SHARE})" >&2
    return 2
  }
  mkdir -p "${report_dir}/measured" && cp "${tmp}/${name}.json" "${report_dir}/measured/" || return 2
}

# mutation_run_all PKG...: runs each package whole, into results and failed.
mutation_run_all() {
  local pkg n=0 out
  # A package that can't be measured doesn't stop the others: one slow
  # package once hid every other package's score for weeks. The run still
  # fails (2) at the end.
  for pkg in "$@"; do
    n=$((n + 1))
    out="${tmp}/pkg${n}.json"
    echo "== gremlins ${pkg}" >&2
    if ! mutation_package "${gremlins}" "${pkg}" "${out}" "${tmp}" "${report_dir}" ""; then
      failed+=("${pkg}")
      continue
    fi
    results+=(--result "${pkg}=${out}")
  done
}

# mutation_summarize: compares the results with the baseline, and exits.
mutation_summarize() {
  local rc=0 args
  if ((${#results[@]})); then
    args=(summarize --project "${project}" --mode "${MUTATION_MODE}"
      --prune-cmd "$(mutation_prune_cmd "${project}")")
    [[ -z "${report_dir}" ]] || args+=(--report-dir "${report_dir}")
    "${bin}" "${args[@]}" "${results[@]}" || rc=$?
  fi
  if ((${#failed[@]})); then
    echo "mutation.sh: not measured: ${failed[*]}" >&2
    exit 2
  fi
  exit "${rc}"
}

# mutation_package GREMLINS PKG OUT TMP REPORT_DIR EXCLUDES: mutation_run_package,
# with what went wrong said, and the log kept in REPORT_DIR (when set) for
# the CI artifact. Fails when PKG has no report to score.
mutation_package() {
  local pkg="$2" out="$3" report_dir="$5" log="${3%.json}.log" rc=0
  mutation_run_package "$1" "${pkg}" "${out}" "$4" "$6" || rc=$?
  if [[ -n "${report_dir}" ]]; then
    mkdir -p "${report_dir}/logs"
    cp "${log}" "${report_dir}/logs/$(tr '/.' '__' <<< "${pkg}")${MUTATION_SHARE:+.${MUTATION_SHARE/\//-of-}}.log" 2> /dev/null || true
  fi
  if ((rc != 0)); then
    if ((rc == 124 || rc == 137)); then
      echo "mutation.sh: ${pkg} was cut off at ${MUTATION_PACKAGE_TIMEOUT:-7200}s (MUTATION_PACKAGE_TIMEOUT), $(mutation_decided "${log}") mutants decided; its output:" >&2
    else
      echo "mutation.sh: ${pkg} couldn't be measured; its output:" >&2
    fi
    tail -n 20 "${log}" >&2 || true
    return 1
  fi
  if [[ ! -s "${out}" ]]; then
    # With nothing to mutate gremlins exits 0 and writes no file.
    grep -q "No results to report" "${log}" || {
      echo "mutation.sh: gremlins wrote no report for ${pkg}" >&2
      return 1
    }
    echo '{"schema_version":1,"files":[]}' > "${out}"
  fi
}

# mutation_decided LOG: how many mutants gremlins' log gives a verdict.
mutation_decided() {
  grep -cE '^ *(KILLED|LIVED|(RUN )?TIMED OUT) ' "$1" || true
}

# mutation_rel PROJECT_ABS: the project's path from the repo root, or its
# base name for a checkout elsewhere (a worktree of another branch).
mutation_rel() {
  local root
  root="$(cd "${MUTATION_ROOT}" && pwd -P)"
  case "$1" in
    "${root}"/*) echo "${1#"${root}"/}" ;;
    *) basename "$1" ;;
  esac
}

# mutation_slug PROJECT_ABS: mutation_rel with / as -, as the report's name.
mutation_slug() {
  mutation_rel "$1" | tr '/' '-'
}

mutation_prune_cmd() {
  echo "dev-tools/mutation/mutation.sh $(mutation_rel "$1") --prune"
}
