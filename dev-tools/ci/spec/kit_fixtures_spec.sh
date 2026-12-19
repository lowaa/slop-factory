# shellcheck shell=bash

Describe 'kit_fixtures.sh'
  setup_copies() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/dev-tools/ci"
    CHECK="${SCRATCH}/dev-tools/ci/kit_fixtures.sh"
    cp "${SHELLSPEC_PROJECT_ROOT}/kit_fixtures.sh" "${CHECK}"
    export GOWORK="${AFFECTED_REAL_ROOT}/go.work"
    "${CHECK}" --update
  }
  BeforeEach 'setup_copies'
  AfterEach 'scratch_cleanup'

  It 'refreshes every tracked JS fixture from the workspace kit'
    When run diff -r -x .gitattributes "${AFFECTED_REAL_ROOT}/testdata/go-server-kit" "${SCRATCH}/testdata/go-server-kit"
    The status should be success
    The output should eq ''
  End

  It 'rejects drift and names the refresh command'
    stale_copy() {
      echo stale > "${SCRATCH}/testdata/go-server-kit/privacy/inventory/testdata/retention.golden.md"
      "${CHECK}"
    }
    When run stale_copy
    The status should be failure
    The stderr should include 'retention.golden.md'
    The stderr should include 'kit_fixtures.sh --update'
  End
End
