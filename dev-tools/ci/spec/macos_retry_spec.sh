# shellcheck shell=bash
# shellcheck disable=SC2034 # the stub reads STUB_OPEN

Describe 'macos_retry.sh'
  BeforeEach macos_setup
  AfterEach macos_cleanup

  retry() { "${RETRY_SH:-${SHELLSPEC_PROJECT_ROOT}/macos_retry.sh}"; }

  Describe 'rerunning'
    It 'reruns what was cancelled when nothing else went wrong'
      past_run 9 completed 0 changes=ok 'macos (a)=ok' 'macos (b)=waiting'
      When run retry
      The status should be success
      The output should include 'macos (b)'
      The result of function macos_writes should eq 'gh api -X POST repos/o/r/actions/runs/9/rerun-failed-jobs'
    End

    Describe
      Parameters
        'macos (a)=failed'
        'macos (a)=partial'
      End
      It "reruns only a job that never started beside $1"
        past_run 9 completed 0 "$1" b=waiting
        When run retry
        The status should be success
        The output should include 'rerunning only 98 b in https://example.test/9'
        The result of function macos_writes should eq 'gh api -X POST repos/o/r/actions/jobs/98/rerun'
      End
    End

    It 'reruns it all when the changes job failed, which skips every other'
      past_run 9 completed 0 changes=failed 'macos (a)=skipped' 'macos (b)=skipped'
      When run retry
      The status should be success
      The output should include 'macos (a)'
      The result of function macos_writes should eq 'gh api -X POST repos/o/r/actions/runs/9/rerun-failed-jobs'
    End

    It 'passes over the run of a pull request from a branch called main'
      EVENT=pull_request past_run 9 completed 0 'macos (a)=waiting'
      past_run 8 completed 0 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'https://example.test/8 got a machine'
      The result of function macos_writes should eq ''
    End

    It 'does nothing when every macOS job got a machine'
      past_run 9 completed 0 changes=ok 'macos (a)=failed'
      When run retry
      The status should be success
      The output should include 'got a machine'
      The result of function macos_writes should eq ''
    End

    It 'does nothing while the newest run is going'
      past_run 9 in_progress 0 'macos (a)=waiting'
      past_run 8 completed 1 'macos (a)=waiting'
      When run retry
      The status should be success
      The output should include 'is in_progress'
      The result of function macos_writes should eq ''
    End

    It 'does nothing with no run on main'
      When run retry
      The status should be success
      The output should eq 'no macOS run on main'
    End

    It 'fails when a run cannot be read'
      past_run 9 completed 0 'macos (a)=waiting'
      rm "${SCRATCH}/jobs_9.json"
      When run retry
      The status should be failure
      The stderr should include 'jobs_9.json'
      The result of function macos_writes should eq ''
    End
  End

  Describe 'the issue'
    issue_writes() { grep '^gh issue\|^- ' "${SCRATCH}/writes" || true; }

    It 'opens when a job has waited past the limit, naming only that job'
      past_run 9 completed 0 'macos (a)=waiting' 'macos (b)=waiting' 'macos (c)=ok'
      past_run 8 completed 2 'macos (a)=waiting' 'macos (b)=ok' 'macos (c)=waiting'
      past_run 7 completed 4 'macos (a)=waiting' 'macos (b)=waiting' 'macos (c)=waiting'
      When run retry
      The status should be success
      The output should include 'rerunning'
      The result of function issue_writes should include 'gh issue create --title macOS CI jobs on main have not run for days'
      The result of function issue_writes should include '- macos (a)'
      The result of function issue_writes should not include '(b)'
      The result of function issue_writes should not include '(c)'
    End

    # Long since it last ran, but main was quiet: it has waited an hour.
    It 'counts from the first run it missed, not from when it last ran'
      past_run 9 completed 0 'macos (a)=waiting'
      past_run 8 completed 9 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'rerunning'
      The result of function issue_writes should eq ''
    End

    It 'counts a job that ran and failed as having run'
      past_run 9 completed 0 'macos (a)=waiting'
      past_run 8 completed 2 'macos (a)=failed'
      past_run 7 completed 4 'macos (a)=waiting'
      When run retry
      The status should be success
      The output should include 'rerunning'
      The result of function issue_writes should eq ''
    End

    It 'does not count one cancelled part-way as having run'
      past_run 9 completed 0 'macos (a)=waiting'
      past_run 8 completed 2 'macos (a)=partial'
      past_run 7 completed 4 'macos (a)=waiting'
      When run retry
      The status should be success
      The output should include 'rerunning'
      The result of function issue_writes should include '- macos (a)'
    End

    It 'is not opened twice'
      STUB_OPEN=42
      past_run 9 completed 4 'macos (a)=waiting'
      When run retry
      The status should be success
      The output should include 'rerunning'
      The result of function issue_writes should eq ''
    End

    It 'closes when none waits'
      STUB_OPEN=42
      past_run 9 completed 0 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'got a machine'
      The result of function macos_writes should eq 'gh issue close 42 --comment They have run again: https://example.test/9'
    End

    It 'does not open for a run that is still going'
      past_run 9 in_progress 4 'macos (a)=waiting'
      past_run 8 completed 5 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'nothing to retry yet'
      The result of function macos_writes should eq ''
    End

    It 'stays open while a rerun of the newest run is going'
      STUB_OPEN=42
      past_run 9 in_progress 4 'macos (a)=waiting'
      past_run 8 completed 5 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'nothing to retry yet'
      The result of function macos_writes should eq ''
    End
  End
End
