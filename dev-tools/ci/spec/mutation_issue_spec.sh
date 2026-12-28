# shellcheck shell=bash
# shellcheck disable=SC2034 # the stub reads the STUB_ variables

Describe 'mutation_issue.sh'
  # A gh stub: logs each call, one a line, and answers `issue list` with
  # STUB_OPEN (the open issue's number, or nothing). The stub applies no
  # --jq: it prints what the filter would have.
  setup() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/bin"
    export STUB_LOG="${SCRATCH}/log" STUB_OPEN='' RUN_URL='https://example.test/run/1'
    : > "${STUB_LOG}"
    cat > "${SCRATCH}/bin/gh" << 'EOF'
#!/usr/bin/env bash
echo "gh $*" >> "${STUB_LOG}"
if [[ "$1 $2" == "issue list" && -n "${STUB_OPEN}" ]]; then
  echo "${STUB_OPEN}"
fi
EOF
    chmod +x "${SCRATCH}/bin/gh"
    PATH="${SCRATCH}/bin:${PATH}"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  issue() { "${SHELLSPEC_PROJECT_ROOT}/mutation_issue.sh" "$@"; }
  writes() { grep -v '^gh issue list' "${STUB_LOG}" || true; }
  lists() { grep '^gh issue list' "${STUB_LOG}" || true; }

  It 'opens the issue when a run fails and none is open'
    When call issue failure
    The status should be success
    The result of function writes should start with 'gh issue create --title The weekly mutation run is failing --body The whole mutation run on main failed: https://example.test/run/1'
  End

  It 'looks for it among the open issues, matching the title exactly'
    When call issue failure
    The status should be success
    The result of function lists should include '--state open'
    The result of function lists should include 'select(.title == "The weekly mutation run is failing")'
  End

  It 'comments on the open issue when a run fails again'
    STUB_OPEN=42
    When call issue failure
    The status should be success
    The result of function writes should eq 'gh issue comment 42 --body Failed again: https://example.test/run/1'
  End

  It 'closes the open issue when a run is green'
    STUB_OPEN=42
    When call issue success
    The status should be success
    The result of function writes should eq 'gh issue close 42 --comment Green again: https://example.test/run/1'
  End

  It 'does nothing on a green run with no issue open'
    When call issue success
    The status should be success
    The result of function writes should eq ''
  End

  It 'does nothing for a cancelled run'
    When call issue cancelled
    The status should be success
    The stderr should include 'nothing to do'
    The contents of file "${STUB_LOG}" should eq ''
  End

  It 'needs the run page'
    unset RUN_URL
    When call issue failure
    The status should eq 2
    The stderr should include 'usage'
  End
End
