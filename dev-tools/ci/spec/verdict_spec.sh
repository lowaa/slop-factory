# shellcheck shell=bash

Describe 'verdict.sh'
  setup() {
    SCRATCH="$(mktemp -d)"
    export GITHUB_STEP_SUMMARY="${SCRATCH}/summary"
    : > "${GITHUB_STEP_SUMMARY}"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  # needs KEY=RESULT...: the needs context, changes passed.
  needs() {
    NEEDS="$(printf '%s\n' changes=success "$@" | jq -R 'split("=") | {(.[0]): {result: .[1]}}' | jq -s add)"
    export NEEDS
  }
  verdict() { "${VERDICT_SH:-${SHELLSPEC_PROJECT_ROOT}/verdict.sh}"; }

  It 'passes when every job passed or was skipped'
    needs lint=success slop-bot=skipped
    When run verdict
    The status should eq 0
    The contents of file "${GITHUB_STEP_SUMMARY}" should eq ''
  End

  It 'fails, naming each job that did not pass and no other'
    needs lint=failure slop-bot=success dev-tools=cancelled
    When run verdict
    The status should eq 1
    The stderr should eq 'Failed:
- lint: failure
- dev-tools: cancelled'
    The output should eq '::error title=Failed::- lint: failure%0A- dev-tools: cancelled'
    The contents of file "${GITHUB_STEP_SUMMARY}" should include '- lint: failure'
  End

  Describe 'the changes job, which decides what is skipped'
    Parameters
      skipped
      failure
    End
    It "fails when it is $1"
      needs lint=success changes="$1"
      When run verdict
      The status should eq 1
      The stderr should include "changes: $1"
      The output should include 'error'
    End
  End

  It 'needs the results'
    unset NEEDS
    When run verdict
    The status should eq 2
    The stderr should include 'usage'
  End
End
