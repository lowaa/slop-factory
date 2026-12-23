# shellcheck shell=bash
# shellcheck disable=SC2034 # the stubs read the STUB_ variables

Describe 'quality_prune.sh'
  # A scratch repo with two projects on quality_lib.sh (p, and nested
  # tools/q) and one quality.sh that isn't (other). A project's quality.sh
  # logs its arguments and, unless STUB_FAIL names it, writes STUB_COVERAGE
  # into its coverage.txt, as a prune would. A gh stub logs every call;
  # `issue list` answers STUB_OPEN, `issue view` STUB_BODY.
  setup() {
    SCRATCH="$(mktemp -d)"
    REPO="${SCRATCH}/repo"
    mkdir -p "${SCRATCH}/bin" "${REPO}"
    export QUALITY_PRUNE_ROOT="${REPO}" STUB_LOG="${SCRATCH}/log" STUB_OPEN='' STUB_BODY='' STUB_FAIL='' STUB_COVERAGE='./a 90.0'
    export GH_REPO=o/r RUN_ID=77 RUN_URL='https://example.test/run/77'
    : > "${STUB_LOG}"
    git -C "${REPO}" init -q -b main
    for p in p tools/q; do
      mkdir -p "${REPO}/${p}/quality_baseline"
      cat > "${REPO}/${p}/quality.sh" << EOF
#!/usr/bin/env bash
# . quality_lib.sh
echo "${p} \$*" >> "\${STUB_LOG}"
[[ "\${STUB_FAIL}" != "${p}" ]] || exit 1
echo "\${STUB_COVERAGE}" > "\$(dirname "\$0")/quality_baseline/coverage.txt"
EOF
      chmod +x "${REPO}/${p}/quality.sh"
      echo './a 80.0' > "${REPO}/${p}/quality_baseline/coverage.txt"
    done
    mkdir -p "${REPO}/other"
    printf '#!/usr/bin/env bash\n' > "${REPO}/other/quality.sh"
    git_in "${REPO}" add -A
    git_in "${REPO}" commit -q -m base
    cat > "${SCRATCH}/bin/gh" << 'EOF'
#!/usr/bin/env bash
echo "gh $*" >> "${STUB_LOG}"
case "$1 $2" in
  'issue create' | 'issue edit' | 'issue close' | 'issue comment') echo "gh $*" >> "${STUB_LOG}.writes" ;;
esac
case "$1 $2" in
  'issue list') [[ -z "${STUB_OPEN}" ]] || echo "${STUB_OPEN}" ;;
  'issue view') echo "${STUB_BODY}" ;;
  'issue create') echo 'https://github.com/o/r/issues/7' ;;
esac
EOF
    chmod +x "${SCRATCH}/bin/gh"
    PATH="${SCRATCH}/bin:${PATH}"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  prune() { "${SHELLSPEC_PROJECT_ROOT}/quality_prune.sh" "$@"; }
  # measure: both projects' prunes into $SCRATCH/dl, laid out as
  # `gh run download` lays out several artifacts, then the checkout reset.
  measure() {
    local p
    for p in p tools/q; do
      prune run "${p}" "${SCRATCH}/out-${p//\//-}" 2> /dev/null || continue
      mkdir -p "${SCRATCH}/dl"
      mv "${SCRATCH}/out-${p//\//-}" "${SCRATCH}/dl/quality-baseline-${p//\//-}"
    done
    git -C "${REPO}" checkout -q -- .
  }
  log() { cat "${STUB_LOG}"; }
  writes() { cat "${STUB_LOG}.writes" 2> /dev/null || true; }

  It 'lists the projects built on quality_lib.sh'
    When call prune projects
    The status should be success
    The output should eq '["p","tools/q"]'
  End

  Describe 'run'
    It 'prunes over at least three runs'
      When call prune run p "${SCRATCH}/out"
      The status should be success
      The stderr should include 'p/quality.sh --prune --runs=3'
      The result of function log should eq 'p --prune --runs=3'
      The contents of file "${SCRATCH}/out/baselines/p/quality_baseline/coverage.txt" should eq './a 90.0'
      The contents of file "${SCRATCH}/out/commit" should eq "$(git -C "${REPO}" rev-parse HEAD)"
    End

    It "takes more when the project's coverage_runs asks"
      printf '# why\n5\n' > "${REPO}/p/quality_baseline/coverage_runs"
      When call prune run p "${SCRATCH}/out"
      The status should be success
      The stderr should include '--runs=5'
      The result of function log should eq 'p --prune --runs=5'
    End

    It 'uploads nothing from a failed prune'
      STUB_FAIL=p
      When call prune run p "${SCRATCH}/out"
      The status should be failure
      The stderr should include 'p/quality.sh --prune'
      The path "${SCRATCH}/out/baselines" should not be exist
    End
  End

  Describe 'apply'
    It "copies every project's baselines into the checkout"
      measure
      When call prune apply "${SCRATCH}/dl"
      The status should be success
      The contents of file "${REPO}/p/quality_baseline/coverage.txt" should eq './a 90.0'
      The contents of file "${REPO}/tools/q/quality_baseline/coverage.txt" should eq './a 90.0'
    End

    It 'refuses a baseline main changed since the run, copying nothing'
      measure
      echo './a 85.0' > "${REPO}/tools/q/quality_baseline/coverage.txt"
      git_in "${REPO}" commit -q -am 'a sync'
      When call prune apply "${SCRATCH}/dl"
      The status should be failure
      The stderr should include 'changed since the run measured'
      The stderr should include 'tools/q/quality_baseline/coverage.txt'
      The stderr should include 'gh workflow run quality_prune.yml'
      The contents of file "${REPO}/p/quality_baseline/coverage.txt" should eq './a 80.0'
    End

    It "refuses a file outside a project's quality_baseline/"
      measure
      mkdir -p "${SCRATCH}/dl/x/baselines/other/quality_baseline"
      echo boom > "${SCRATCH}/dl/x/baselines/other/quality_baseline/coverage.txt"
      When call prune apply "${SCRATCH}/dl"
      The status should be failure
      The stderr should include "not a project's quality_baseline/ file"
      The contents of file "${REPO}/p/quality_baseline/coverage.txt" should eq './a 80.0'
    End

    It "refuses a run of a commit the checkout doesn't have"
      measure
      echo 0123456789012345678901234567890123456789 > "${SCRATCH}/dl/quality-baseline-p/commit"
      echo 0123456789012345678901234567890123456789 > "${SCRATCH}/dl/quality-baseline-tools-q/commit"
      When call prune apply "${SCRATCH}/dl"
      The status should be failure
      The stderr should include "which this checkout doesn't have"
    End

    It 'refuses an empty download'
      mkdir -p "${SCRATCH}/dl"
      When call prune apply "${SCRATCH}/dl"
      The status should be failure
      The stderr should include 'no baselines'
    End
  End

  Describe 'issue'
    export PROJECTS='["p","tools/q"]'

    It 'opens the issue with the diff and the commands, then names itself in them'
      measure
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should include 'gh issue create --title Weekly quality prune: improvements to record'
      The result of function writes should include '+./a 90.0'
      The result of function writes should include "gh run download 77 -R o/r -p 'quality-baseline-*'"
      The result of function writes should include 'dev-tools/ci/quality_prune.sh apply'
      The result of function writes should include 'gh issue edit 7 --body'
      The result of function writes should include 'Closes #7.'
      The result of function writes should not include 'Not measured'
    End

    It 'names the projects whose prune failed'
      STUB_FAIL=tools/q
      measure
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should include 'Not measured this run (its prune failed; see the run): tools/q'
    End

    It 'updates the open issue when the diff changed'
      measure
      STUB_OPEN=7 STUB_BODY=$'old\n<!-- quality-prune run 77 diff 0000000000000000 -->'
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should start with 'gh issue edit 7 --body'
      The result of function writes should include 'Closes #7.'
    End

    # diff_hash: what the run's marker says of this diff.
    diff_hash() {
      prune apply "${SCRATCH}/dl"
      printf '%s' "$(git -C "${REPO}" diff)" | sha256sum | cut -c1-16
      git -C "${REPO}" checkout -q -- .
    }

    It 'leaves the issue alone on a rerun of the run that wrote it'
      measure
      STUB_OPEN=7 STUB_BODY="<!-- quality-prune run 77 diff $(diff_hash) -->"
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should eq ''
    End

    It "points the issue at a later run's artifacts even when the diff is the same"
      measure
      STUB_OPEN=7 STUB_BODY="<!-- quality-prune run 70 diff $(diff_hash) -->"
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should start with 'gh issue edit 7 --body'
      The result of function writes should include 'gh run download 77'
      The result of function writes should not include 'gh issue comment'
    End

    It 'closes the open issue when main has the numbers'
      STUB_COVERAGE='./a 80.0'
      measure
      STUB_OPEN=7
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should eq 'gh issue close 7 --comment Main has these numbers: https://example.test/run/77'
    End

    It 'keeps the issue open when a project went unmeasured'
      STUB_COVERAGE='./a 80.0' STUB_FAIL=tools/q
      measure
      STUB_OPEN=7
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should eq ''
    End

    It 'fails, touching no issue, when nothing was measured'
      mkdir -p "${SCRATCH}/dl"
      STUB_OPEN=7
      When call prune issue "${SCRATCH}/dl"
      The status should be failure
      The stderr should include 'no baselines'
      The result of function writes should eq ''
    End

    It 'stays quiet with nothing to record and no issue open'
      STUB_COVERAGE='./a 80.0'
      measure
      When call prune issue "${SCRATCH}/dl"
      The status should be success
      The result of function writes should eq ''
    End
  End
End
