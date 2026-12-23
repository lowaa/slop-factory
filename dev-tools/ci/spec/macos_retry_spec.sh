# shellcheck shell=bash
# shellcheck disable=SC2034 # the stub reads STUB_OPEN

Describe 'macos_retry.sh'
  # A gh stub: the runs from runs.json, a run's jobs from jobs_<id>.json, the
  # open issue's number from STUB_OPEN; every write is only logged.
  setup() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/bin"
    export STUB_DIR="${SCRATCH}" STUB_OPEN='' GH_REPO=o/r NOW=1000000000
    : > "${SCRATCH}/writes"
    echo '{"workflow_runs":[]}' > "${SCRATCH}/runs.json"
    cat > "${SCRATCH}/bin/gh" << 'STUB'
#!/usr/bin/env bash
case "$*" in
  *'-X POST'* | 'issue create'* | 'issue close'*) echo "gh $*" >> "${STUB_DIR}/writes" ;;
  *'/workflows/ci.yml/runs?branch=main&event=push'*) cat "${STUB_DIR}/runs.json" ;;
  *'/jobs?'*)
    all="$*"
    id="${all##*/runs/}"
    cat "${STUB_DIR}/jobs_${id%%/*}.json"
    ;;
  'issue list'*) [[ -z "${STUB_OPEN}" ]] || echo "${STUB_OPEN}" ;;
  *) echo "unexpected: gh $*" >&2; exit 1 ;;
esac
STUB
    chmod +x "${SCRATCH}/bin/gh"
    PATH="${SCRATCH}/bin:${PATH}"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  # past_run ID STATUS DAYS_AGO JOB=STATE...: a run on main, given newest
  # first. A job is on macOS unless it is lint or ci-ok; STATE is ok,
  # failed, partial (cancelled part-way) or waiting (never started).
  past_run() {
    local id="$1" status="$2" at=$((NOW - $3 * 86400)) all
    shift 3
    all="$(jq --argjson id "${id}" --arg s "${status}" --argjson at "${at}" \
      '.workflow_runs += [{id: $id, status: $s, created_at: ($at | todateiso8601), html_url: "https://example.test/\($id)"}]' "${SCRATCH}/runs.json")"
    echo "${all}" > "${SCRATCH}/runs.json"
    printf '%s\n' "$@" | jq -R 'split("=") as [$name, $state] | {
      id: ("\($name)" | explode | add), name: $name,
      labels: [if $name == "lint" or $name == "ci-ok" then "ubuntu-latest" else "macos-15" end],
      conclusion: {ok: "success", failed: "failure", partial: "cancelled", waiting: "cancelled"}[$state],
      runner_id: (if $state == "waiting" then 0 else 5 end),
      steps: (if $state == "waiting" then [] else [{}] end)}' |
      jq -s '{jobs: .}' > "${SCRATCH}/jobs_${id}.json"
  }
  retry() { "${RETRY_SH:-${SHELLSPEC_PROJECT_ROOT}/macos_retry.sh}"; }
  writes() { cat "${SCRATCH}/writes"; }

  Describe 'rerunning'
    It 'reruns what was cancelled when nothing else went wrong'
      past_run 9 completed 0 lint=ok 'macos (a)=ok' 'macos (b)=waiting' ci-ok=failed
      When run retry
      The status should be success
      The output should include 'macos (b)'
      The result of function writes should eq 'gh api -X POST repos/o/r/actions/runs/9/rerun-failed-jobs'
    End

    Describe
      Parameters
        lint=failed
        'macos (a)=failed'
        'macos (a)=partial'
      End
      It "reruns only a job that never started beside $1"
        past_run 9 completed 0 "$1" b=waiting ci-ok=failed
        When run retry
        The status should be success
        The output should include 'rerunning only 98 b in https://example.test/9'
        The result of function writes should eq 'gh api -X POST repos/o/r/actions/jobs/98/rerun'
      End
    End

    It 'does nothing when every macOS job got a machine'
      past_run 9 completed 0 lint=failed 'macos (a)=failed' ci-ok=failed
      When run retry
      The status should be success
      The output should include 'got a machine'
      The result of function writes should eq ''
    End

    It 'does nothing while the newest run is going'
      past_run 9 in_progress 0 'macos (a)=waiting'
      past_run 8 completed 1 'macos (a)=waiting'
      When run retry
      The status should be success
      The output should include 'is in_progress'
      The result of function writes should eq ''
    End

    It 'does nothing with no run on main'
      When run retry
      The status should be success
      The output should eq 'no ci run on main'
    End

    It 'fails when a run cannot be read'
      past_run 9 completed 0 'macos (a)=waiting'
      rm "${SCRATCH}/jobs_9.json"
      When run retry
      The status should be failure
      The stderr should include 'jobs_9.json'
      The result of function writes should eq ''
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
      The result of function writes should eq 'gh issue close 42 --comment They have run again: https://example.test/9'
    End

    It 'does not open for a run that is still going'
      past_run 9 in_progress 4 'macos (a)=waiting'
      past_run 8 completed 5 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'nothing to retry yet'
      The result of function writes should eq ''
    End

    It 'stays open while a rerun of the newest run is going'
      STUB_OPEN=42
      past_run 9 in_progress 4 'macos (a)=waiting'
      past_run 8 completed 5 'macos (a)=ok'
      When run retry
      The status should be success
      The output should include 'nothing to retry yet'
      The result of function writes should eq ''
    End
  End
End
