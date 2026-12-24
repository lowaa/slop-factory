# shellcheck shell=bash
# shellcheck disable=SC2034 # the gh stub reads the STUB_ variables

Describe 'nightly_report.sh'
  BeforeEach macos_setup
  AfterEach macos_cleanup

  report() {
    RESULT="$1" RUN_URL=https://example.test/run SHA=abc123 \
      "${SHELLSPEC_PROJECT_ROOT}/nightly_report.sh"
  }

  It 'opens an issue for a failing run, naming it'
    When run report failure
    The status should be success
    The output should include 'opened an issue'
    The result of function macos_writes should start with 'gh issue create --title Nightly ci run failing on main --body The nightly run of every ci job failed (failure) on abc123: [the run](https://example.test/run).'
  End

  It 'opens one for a cancelled run too: a hang that hit its time limit'
    When run report cancelled
    The status should be success
    The output should include 'opened'
    The result of function macos_writes should include 'failed (cancelled)'
  End

  It 'leaves an open issue alone while the runs still fail'
    STUB_OPEN=12
    When run report failure
    The status should be success
    The output should include '#12 is open already'
    The result of function macos_writes should eq ''
  End

  It 'closes the issue when a run passes'
    STUB_OPEN=12
    When run report success
    The status should be success
    The output should include 'closed #12'
    The result of function macos_writes should eq 'gh issue close 12 --comment Passes again on abc123 ([run](https://example.test/run)).'
  End

  It 'writes nothing for a passing run with no issue open'
    When run report success
    The status should be success
    The output should eq 'nightly_report.sh: passed'
    The result of function macos_writes should eq ''
  End

  It 'exits 2 without the run to report'
    When run env -u RESULT "${SHELLSPEC_PROJECT_ROOT}/nightly_report.sh"
    The status should eq 2
    The stderr should include 'usage:'
  End
End
