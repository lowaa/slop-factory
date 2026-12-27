#!/usr/bin/env bash
# Shared Go test.sh core, sourced by each Go project's test.sh. Every one
# of them used to spell the same sequence out: the linters, a gofmt -l
# block, go vet, then go test -race, with a few projects adding their own
# twist (a GOWORK=off, a vet matrix, a GORACE default, a SKIP_GO_TESTS
# escape hatch, and two that appended their arguments to ./... instead of
# replacing it). test_go owns the sequence and its twists; a test.sh keeps
# only what is its own: the call, and any extras after it (shellspec, a
# bats suite, a ruff run, a build the tests depend on).
#
#   test_go DIR [OPTION...] -- GO_TEST_ARGS...
#
# Options, each key=value:
#   gowork=off       GOWORK=off for gofmt, vet and the tests: the module
#                    against its own go.mod, not the repo workspace.
#                    Default: inherit the caller's GOWORK.
#   vet=GOOS[,GOOS]  vet once per GOOS, in order (dev-tools/gate needs
#                    both platforms from either). Default: vet the host.
#   gorace=VALUE     GORACE=VALUE if GORACE is unset, before go test.
#   skip=VAR         when ${VAR} is 1, lint, format-check and vet still
#                    run but go test is skipped: CI runs the suite once,
#                    in quality.sh, so test.sh keeps its lint.
# The -- separates the options from the go-test arguments, which replace
# ./... whenever any are given.
#
# Environment:
#   TEST_GO_LINT     the linter to run first (default
#                    <repo>/dev-tools/lint/go.sh, the module's own
#                    directory as its argument); the specs point it at a
#                    stub. go.sh sets its own workspace, so the linter
#                    always runs before GOWORK is touched.
#
# A test.sh calls it as a plain command (set -euo pipefail at its top);
# test_go runs in a subshell, so its cd and exports never leak into the
# caller's extras.
TEST_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=SCRIPTDIR/require_bash.sh
. "${TEST_LIB_DIR}/require_bash.sh"
TEST_ROOT="$(cd "${TEST_LIB_DIR}/.." && pwd)"
# shellcheck disable=SC2034 # read by test_go below
TEST_GO_LINT="${TEST_GO_LINT:-${TEST_ROOT}/dev-tools/lint/go.sh}"

# test_go_usage: the usage error, on stderr, exiting 2.
test_go_usage() {
  cat >&2 << 'EOF'
usage: test_go DIR [gowork=off] [vet=GOOS[,GOOS]] [gorace=VALUE] [skip=VAR] -- GO_TEST_ARGS...
EOF
  exit 2
}

# test_go DIR [OPTION...] -- GO_TEST_ARGS...: lint, format-check, vet
# and test DIR, as described above. Fails on the first step that does.
test_go() (
  local dir="" gowork="" vet="" gorace="" skip=""
  local -a test_args=()
  while (($#)); do
    case "$1" in
      --)
        shift
        test_args=("$@")
        break
        ;;
      gowork=off) gowork=off ;;
      vet=?*) vet="${1#vet=}" ;;
      gorace=?*) gorace="${1#gorace=}" ;;
      skip=?*) skip="${1#skip=}" ;;
      *=*) test_go_usage ;;
      -*) test_go_usage ;;
      *)
        [[ -z "${dir}" ]] || test_go_usage
        dir="$1"
        ;;
    esac
    shift
  done
  [[ -n "${dir}" ]] || test_go_usage
  [[ -z "${skip}" || "${skip}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || test_go_usage
  [[ -d "${dir}" ]] || {
    echo "test_go: ${dir} is not a directory" >&2
    exit 2
  }
  # The linters (dev-tools/lint/README.md), on the host.
  "${TEST_GO_LINT}" "${dir}" || exit 1
  cd "${dir}" || exit 1
  [[ "${gowork}" != off ]] || export GOWORK=off
  # The toolchain's own, not PATH's: another version formats differently.
  goroot="$(go env GOROOT)" || exit 1
  unformatted="$("${goroot}/bin/gofmt" -l .)" || exit 1
  if [[ -n "${unformatted}" ]]; then
    echo "gofmt needed:" >&2
    echo "${unformatted}" >&2
    exit 1
  fi
  if [[ -n "${vet}" ]]; then
    IFS=, read -r -a gooses <<< "${vet}"
    for goos in "${gooses[@]}"; do
      GOOS="${goos}" go vet ./... || exit 1
    done
  else
    go vet ./... || exit 1
  fi
  if [[ -n "${skip}" && "${!skip:-}" == 1 ]]; then
    echo "${skip}=1: skipping go test" >&2
    exit 0
  fi
  [[ -z "${gorace}" ]] || export GORACE="${GORACE:-${gorace}}"
  if ((${#test_args[@]})); then
    go test -race "${test_args[@]}" || exit 1
  else
    go test -race ./... || exit 1
  fi
)
