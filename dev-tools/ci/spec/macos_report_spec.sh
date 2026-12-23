# shellcheck shell=bash
# shellcheck disable=SC2034,SC2016 # the gh stub reads the STUB_ variables; the backticks are Markdown

Describe 'macos_report.sh'
  BeforeEach macos_setup
  AfterEach macos_cleanup

  report() { "${REPORT_SH:-${SHELLSPEC_PROJECT_ROOT}/macos_report.sh}"; }
  tag_at() { echo "[{\"ref\":\"refs/tags/slop-bot-macos-ok-old\",\"object\":{\"sha\":\"other\"}},{\"ref\":\"refs/tags/slop-bot-macos-ok\",\"object\":{\"sha\":\"$1\"}}]" > "${SCRATCH}/tag.json"; }

  Describe 'the issue'
    issue_writes() { grep -v '^gh api' "${SCRATCH}/writes" || true; }

    It 'opens for a job that failed, naming the merge it first failed on and the last it passed on'
      past_run 9 completed 0 'macos (a)=failed' 'macos (b)=ok'
      past_run 8 completed 1 'macos (a)=waiting' 'macos (b)=ok'
      past_run 7 completed 2 'macos (a)=failed' 'macos (b)=ok'
      past_run 6 completed 3 'macos (a)=ok' 'macos (b)=failed'
      past_run 5 completed 4 'macos (a)=failed' 'macos (b)=failed'
      When run report
      The status should be success
      The output should include 'macos (a): failed'
      The result of function issue_writes should start with 'gh issue create --title macOS job failing on main: macos (a) --body **Fix this ahead of other slop-bot work:**'
      The result of function issue_writes should include '- First failed on: sha7 `Merge #7` ([run](https://example.test/7)), [the job](https://example.test/7/job/'
      The result of function issue_writes should include '- Last passed on: sha6 `Merge #6` ([run](https://example.test/6))'
      The result of function issue_writes should include '<!-- macos-report run=7 -->'
      The result of function issue_writes should not include '(b)'
    End

    It 'opens one for each job that failed'
      past_run 9 completed 0 'macos (a)=failed' slop-bot-macos=failed
      When run report
      The status should be success
      The output should include 'failed'
      The result of function issue_writes should include 'failing on main: macos (a)'
      The result of function issue_writes should include 'failing on main: slop-bot-macos'
      The result of function issue_writes should include 'Last passed on: no run on record'
    End

    It 'opens while other jobs of the run still wait'
      past_run 9 in_progress 0 'macos (a)=failed' 'macos (b)=going'
      When run report
      The status should be success
      The output should include 'macos (b): none'
      The result of function issue_writes should include 'failing on main: macos (a)'
    End

    It 'counts a job cancelled part-way as failed: it may have hung'
      past_run 9 completed 0 'macos (a)=partial'
      When run report
      The status should be success
      The output should include 'macos (a): failed'
      The result of function issue_writes should include 'issue create'
    End

    It 'is not opened twice'
      STUB_OPEN=42
      past_run 9 completed 0 'macos (a)=failed'
      past_run 8 completed 0 'macos (a)=failed'
      When run report
      The status should be success
      The output should include 'macos (a): failed'
      The result of function issue_writes should eq ''
    End

    It 'closes when the job passes'
      STUB_OPEN=42 STUB_BODY='text <!-- macos-report run=8 -->'
      past_run 9 completed 0 'macos (a)=ok'
      past_run 8 completed 0 'macos (a)=failed'
      When run report
      The status should be success
      The output should include 'macos (a): passed'
      The result of function issue_writes should eq 'gh issue close 42 --comment Passes again on sha9 `Merge #9` ([run](https://example.test/9))'
    End

    It 'closes when the run that failed passes on a rerun'
      STUB_OPEN=42 STUB_BODY='<!-- macos-report run=9 -->'
      past_run 9 completed 0 'macos (a)=ok'
      When run report
      The status should be success
      The output should include 'macos (a): passed'
      The result of function issue_writes should include 'issue close 42'
    End

    Describe 'a pass from before the failure, whose run is being tried again'
      Parameters
        going
        waiting
      End
      It "leaves it open when the rerun is $1"
        STUB_OPEN=42 STUB_BODY='<!-- macos-report run=9 -->'
        past_run 9 in_progress 0 "macos (a)=$1"
        past_run 8 completed 0 'macos (a)=ok'
        When run report
        The status should be success
        The output should include 'macos (a): passed'
        The result of function issue_writes should eq ''
      End
    End

    Describe 'a job with no result yet'
      Parameters
        going
        waiting
        skipped
      End
      It "says nothing for one that is $1"
        STUB_OPEN=42
        past_run 9 in_progress 0 "macos (a)=$1"
        When run report
        The status should be success
        The output should include 'macos (a): none'
        The result of function issue_writes should eq ''
      End
    End

    It 'knows the jobs when the newest run was replaced before it had any'
      past_run 9 completed 0
      past_run 8 completed 0 'macos (a)=failed'
      When run report
      The status should be success
      The output should include 'macos (a): failed'
      The result of function issue_writes should include 'First failed on: sha8'
    End

    It 'takes no result from a pull request from a branch called main'
      EVENT=pull_request past_run 9 completed 0 'macos (a)=failed'
      EVENT=workflow_dispatch past_run 8 completed 0 'macos (a)=ok'
      When run report
      The status should be success
      The output should include 'macos (a): passed'
      The result of function issue_writes should eq ''
    End

    It 'fails when a run cannot be read'
      past_run 9 completed 0 'macos (a)=failed'
      rm "${SCRATCH}/jobs_9.json"
      When run report
      The status should be failure
      The stderr should include 'jobs_9.json'
      The result of function macos_writes should eq ''
    End

    It 'does nothing with no run on main'
      When run report
      The status should be success
      The output should include 'nothing newer'
      The result of function macos_writes should eq ''
    End
  End

  Describe 'slop-bot-macos-ok'
    tag_writes() { grep '^gh api' "${SCRATCH}/writes" || true; }
    good() { past_run "$1" completed 0 slop-bot-macos=ok 'macos (go-libraries)=ok' "${@:2}"; }

    It 'is made on the newest commit all of slop-bot passed on, whatever else failed'
      past_run 9 completed 0 slop-bot-macos=ok 'macos (go-libraries)=failed'
      past_run 8 completed 0 slop-bot-macos=waiting 'macos (go-libraries)=ok'
      good 7 'macos (dev-tools)=failed'
      good 6
      When run report
      The status should be success
      The output should include 'slop-bot-macos-ok: sha7'
      The result of function tag_writes should eq 'gh api -X POST repos/o/r/git/refs -f ref=refs/tags/slop-bot-macos-ok -f sha=sha7'
    End

    It 'moves forward'
      tag_at sha7
      good 9
      good 7
      When run report
      The status should be success
      The output should include 'slop-bot-macos-ok: sha9'
      The result of function tag_writes should eq 'gh api -X PATCH repos/o/r/git/refs/tags/slop-bot-macos-ok -f sha=sha9 -F force=true'
    End

    It 'never moves back, even when its own commit has since failed'
      tag_at sha8
      past_run 9 completed 0 slop-bot-macos=failed 'macos (go-libraries)=ok'
      past_run 8 completed 0 slop-bot-macos=failed 'macos (go-libraries)=ok'
      good 7
      When run report
      The status should be success
      The output should include 'nothing newer than sha8 passed'
      The result of function tag_writes should eq ''
    End

    It 'does not move to a commit that is not after its own'
      STUB_COMPARE=behind
      tag_at elsewhere
      good 9
      When run report
      The status should be success
      The output should include 'nothing newer than elsewhere passed'
      The result of function tag_writes should eq ''
    End

    It 'does not pass over a run it cannot read'
      past_run 9 completed 0 'macos (a)=ok'
      good 8
      good 7
      rm "${SCRATCH}/jobs_8.json"
      When run report
      The status should be failure
      The output should include 'macos (a): passed'
      The stderr should include 'jobs_8.json'
      The result of function tag_writes should eq ''
    End

    # A renamed job would leave the tag where it is, unnoticed.
    unknown_jobs() {
      local yml="${MACOS_YML:-${AFFECTED_REAL_ROOT}/.github/workflows/macos.yml}" job
      local -a jobs
      mapfile -t jobs < <(sed -n 's/^SLOP_BOT_JOBS=(\(.*\))$/\1/p' "${SHELLSPEC_PROJECT_ROOT}/macos_report.sh" | grep -o '"[^"]*"' | tr -d '"')
      ((${#jobs[@]})) || echo "no SLOP_BOT_JOBS"
      for job in "${jobs[@]}"; do
        grep -qxF -e "    name: ${job}" -e "  ${job}:" "${yml}" || echo "${job}"
      done
    }
    It "goes by jobs macos.yml has"
      When call unknown_jobs
      The output should eq ''
    End
  End
End
