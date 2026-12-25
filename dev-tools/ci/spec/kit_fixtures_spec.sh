# shellcheck shell=bash

Describe 'kit_fixtures.sh'
  setup_copies() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/dev-tools/ci" "${SCRATCH}/js-components"
    CHECK="${SCRATCH}/dev-tools/ci/kit_fixtures.sh"
    cp "${SHELLSPEC_PROJECT_ROOT}/kit_fixtures.sh" "${CHECK}"
    # privacy parked, router not: what the fixtures' readers decide.
    printf '# parked\n\njs-components/privacy\n' > "${SCRATCH}/js-components/parked.txt"
    export GOWORK="${AFFECTED_REAL_ROOT}/go.work"
    "${CHECK}" --update
  }
  BeforeEach 'setup_copies'
  AfterEach 'scratch_cleanup'

  It 'refreshes every tracked JS fixture from the workspace kit, parked readers included'
    When run diff -r -x .gitattributes "${AFFECTED_REAL_ROOT}/testdata/go-server-kit" "${SCRATCH}/testdata/go-server-kit"
    The status should be success
    The output should eq ''
  End

  It 'rejects drift in a fixture a tested package reads, and names the refresh command'
    stale_copy() {
      echo stale > "${SCRATCH}/testdata/go-server-kit/auth/login/testdata/local_redirect_cases.json"
      "${CHECK}"
    }
    When run stale_copy
    The status should be failure
    The stderr should include 'local_redirect_cases.json'
    The stderr should include 'kit_fixtures.sh --update'
  End

  It 'lets a fixture drift while the package that reads it is parked'
    stale_parked() {
      echo stale > "${SCRATCH}/testdata/go-server-kit/privacy/inventory/testdata/retention.golden.md"
      "${CHECK}"
    }
    When run stale_parked
    The status should be success
  End

  It 'compares it again once its package leaves the list'
    stale_unparked() {
      echo stale > "${SCRATCH}/testdata/go-server-kit/privacy/inventory/testdata/retention.golden.md"
      echo '# none parked' > "${SCRATCH}/js-components/parked.txt"
      "${CHECK}"
    }
    When run stale_unparked
    The status should be failure
    The stderr should include 'retention.golden.md'
  End

  It 'fails without the list, rather than comparing as if nothing were parked'
    no_list() {
      rm "${SCRATCH}/js-components/parked.txt"
      "${CHECK}"
    }
    When run no_list
    The status should be failure
    The stderr should include 'parked.txt'
  End
End
