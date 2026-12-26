# Tests for review.sh's handling of --intent, with a stub for the
# reviewer that `go tool -n` names: the script cd's into its own directory
# before running it, so a relative path only keeps meaning if review.sh
# resolves it first.
#
#   bats/run.sh slop-review/review.bats   # from the repo root

setup() {
  bats_load_library repo_test
  mkdir -p "${BATS_TEST_TMPDIR}/bin" "${BATS_TEST_TMPDIR}/work/sub"
  cat > "${BATS_TEST_TMPDIR}/bin/go" << 'STUB'
#!/usr/bin/env bash
case "$*" in
  "tool -n "*) echo "${REVIEWER_STUB}" ;;
  "env GOROOT") echo /stub/goroot ;;
  *) exit 1 ;;
esac
STUB
  export REVIEWER_STUB="${BATS_TEST_TMPDIR}/reviewer"
  cat > "${REVIEWER_STUB}" << 'STUB'
#!/usr/bin/env bash
printf 'cwd=%s\n' "$(pwd -P)" > "${REVIEWER_CALLS}"
printf 'env=%s\n' "${SLOP_REVIEW_INTENT:-}" >> "${REVIEWER_CALLS}"
printf 'arg=%s\n' "$@" >> "${REVIEWER_CALLS}"
STUB
  chmod +x "${BATS_TEST_TMPDIR}/bin/go" "${REVIEWER_STUB}"
  export REVIEWER_CALLS="${BATS_TEST_TMPDIR}/reviewer.calls"
  export PATH="${BATS_TEST_TMPDIR}/bin:${PATH}"
  unset SLOP_REVIEW_INTENT
  WORK="$(cd "${BATS_TEST_TMPDIR}/work" && pwd -P)"
}

@test "a relative --intent <file> is resolved against the caller's directory" {
  cd "${WORK}/sub"
  run "${BATS_TEST_DIRNAME}/review.sh" --intent ../pr.md
  assert_success
  grep -Fx "arg=--intent=${WORK}/sub/../pr.md" "${REVIEWER_CALLS}"
}

@test "a relative --intent=<file> is resolved against the caller's directory" {
  cd "${WORK}"
  run "${BATS_TEST_DIRNAME}/review.sh" --intent=pr.md
  assert_success
  grep -Fx "arg=--intent=${WORK}/pr.md" "${REVIEWER_CALLS}"
}

@test "an absolute --intent is left alone" {
  cd "${WORK}"
  run "${BATS_TEST_DIRNAME}/review.sh" --intent=/tmp/pr.md
  assert_success
  grep -Fx "arg=--intent=/tmp/pr.md" "${REVIEWER_CALLS}"
}

@test "a relative SLOP_REVIEW_INTENT is resolved against the caller's directory" {
  cd "${WORK}"
  SLOP_REVIEW_INTENT=pr.md run "${BATS_TEST_DIRNAME}/review.sh"
  assert_success
  grep -Fx "env=${WORK}/pr.md" "${REVIEWER_CALLS}"
}

@test "--intent without a file is a usage error" {
  run "${BATS_TEST_DIRNAME}/review.sh" --intent
  assert_failure 2
}
