# shellcheck shell=bash

Describe 'verdict.sh'
  # A gh stub answering the run's jobs from ${SCRATCH}/jobs.json, or failing
  # when there is none.
  setup() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/bin"
    export STUB_DIR="${SCRATCH}" RUN_ID=7 GH_REPO=o/r GITHUB_STEP_SUMMARY="${SCRATCH}/summary"
    : > "${GITHUB_STEP_SUMMARY}"
    cat > "${SCRATCH}/bin/gh" << 'STUB'
#!/usr/bin/env bash
echo "gh $*" >> "${STUB_DIR}/log"
cat "${STUB_DIR}/jobs.json"
STUB
    chmod +x "${SCRATCH}/bin/gh"
    PATH="${SCRATCH}/bin:${PATH}"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  # needs KEY=RESULT...: the needs context, changes passed.
  needs() {
    NEEDS="$(printf '%s\n' changes=success "$@" | jq -R 'split("=") | {(.[0]): {result: .[1]}}' | jq -s add)"
    export NEEDS
  }
  # job NAME CONCLUSION RUNNER STEPS: a job as GitHub records it, STEPS a
  # JSON array. Added to the run's.
  job() {
    [[ -f "${SCRATCH}/jobs.json" ]] || echo '{"jobs":[]}' > "${SCRATCH}/jobs.json"
    local all
    all="$(jq --arg n "$1" --arg c "$2" --argjson r "$3" --argjson s "$4" \
      '.jobs += [{name: $n, conclusion: $c, runner_id: $r, steps: $s}]' "${SCRATCH}/jobs.json")"
    echo "${all}" > "${SCRATCH}/jobs.json"
  }
  verdict() { "${VERDICT_SH:-${SHELLSPEC_PROJECT_ROOT}/verdict.sh}"; }

  It 'passes when every job passed or was skipped'
    needs lint=success slop-bot=skipped macos-dev-tools=skipped
    When run verdict
    The status should eq 0
    The path "${SCRATCH}/log" should not be exist
  End

  It 'fails for a failed job, by name'
    needs lint=failure slop-bot=success
    When run verdict
    The status should eq 1
    The stderr should include 'lint: failure'
    The output should include '::error title=Failed::- lint: failure'
    The contents of file "${GITHUB_STEP_SUMMARY}" should include '- lint: failure'
  End

  It 'fails when changes was skipped: nothing was decided'
    needs changes=skipped
    When run verdict
    The status should eq 1
    The stderr should include 'changes: skipped'
    The output should include 'error'
  End

  It 'is not a full pass when a macOS job never got a machine, and names it'
    needs lint=success macos-dev-tools=abandoned macos-slop-review=cancelled
    job 'macos (dev-tools)' cancelled 0 '[]'
    job 'macos (slop-review)' cancelled null '[]'
    When run verdict
    The status should eq 3
    The stderr should include 'Not a full pass'
    The stderr should not include 'Failed'
    The output should include '::warning title=Not a full pass%3A never got a macOS machine::- macos-dev-tools%0A- macos-slop-review'
    The contents of file "${GITHUB_STEP_SUMMARY}" should include '- macos-slop-review'
    The contents of file "${SCRATCH}/log" should include 'repos/o/r/actions/runs/7/jobs?filter=latest'
  End

  Describe 'a cancelled macOS job that is not known to have never started'
    Parameters
      'had a runner and steps' cancelled 12 '[{"name":"Set up job"}]'
      'had a runner but no step yet' cancelled 12 '[]'
      'has steps but no runner on record' cancelled 0 '[{"name":"Set up job"}]'
      'is on record as failed' failure 0 '[]'
      'is not finished on record' '' 0 '[]'
    End
    It "fails when it $1"
      needs macos-dev-tools=cancelled
      job 'macos (dev-tools)' "$2" "$3" "$4"
      When run verdict
      The status should eq 1
      The stderr should include 'macos-dev-tools: cancelled'
      The stderr should not include 'Not a full pass'
      The output should include 'error'
    End
  End

  It 'fails for an abandoned macOS job whose record says it had a runner'
    needs macos-dev-tools=abandoned
    job 'macos (dev-tools)' cancelled 12 '[]'
    When run verdict
    The status should eq 1
    The stderr should include 'macos-dev-tools: abandoned'
    The output should include 'error'
  End

  It 'fails for a macOS job that ran and failed, whatever the record says'
    needs macos-dev-tools=failure macos-slop-review=cancelled
    job 'macos (dev-tools)' cancelled 0 '[]'
    job 'macos (slop-review)' cancelled 0 '[]'
    When run verdict
    The status should eq 1
    The stderr should include 'macos-dev-tools: failure'
    The output should include 'error'
  End

  It 'fails, naming both kinds, when one failed and another never started'
    needs lint=failure macos-dev-tools=cancelled
    job 'macos (dev-tools)' cancelled 0 '[]'
    When run verdict
    The status should eq 1
    The stderr should include 'Not a full pass'
    The stderr should include 'lint: failure'
    The output should include 'title=Failed'
  End

  It 'fails for a Linux job cancelled before it started'
    needs lint=cancelled macos-dev-tools=cancelled
    job lint cancelled 0 '[]'
    job 'macos (dev-tools)' cancelled 0 '[]'
    When run verdict
    The status should eq 1
    The stderr should include 'lint: cancelled'
    The output should include 'error'
  End

  It 'fails when the job is not in the record'
    needs macos-dev-tools=cancelled
    job 'macos (slop-review)' cancelled 0 '[]'
    When run verdict
    The status should eq 1
    The stderr should include 'macos-dev-tools: cancelled'
    The output should include 'error'
  End

  It 'fails when the record cannot be read'
    needs macos-dev-tools=cancelled
    When run verdict
    The status should eq 1
    The stderr should include "could not read the run's jobs"
    The output should include 'error'
  End

  # verdict.sh finds a job's record by its name.
  misnamed() {
    awk '
      /^  [a-z][a-z-]*:$/ { key = $1; sub(/:$/, "", key); names[key] = "" }
      /^    name: / { sub(/^    name: /, ""); names[key] = $0 }
      END {
        for (key in names) if (key ~ /^macos-/) {
          n++
          short = key; sub(/^macos-/, "", short)
          if (names[key] != "macos (" short ")") print key ": " names[key]
        }
        if (!n) print "no macos- jobs"
      }' "${CI_YML:-${AFFECTED_REAL_ROOT}/.github/workflows/ci.yml}"
  }
  It 'knows each macOS job in ci.yml by its name there'
    When call misnamed
    The output should eq ''
  End
End
