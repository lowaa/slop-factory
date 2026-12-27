# shellcheck shell=bash

Describe 'scan_lib.sh'
  setup() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/bin" "${SCRATCH}/goroot/bin"
    # shellcheck disable=SC2016 # the stub's own variables
    printf '#!/usr/bin/env bash\n[[ "$*" == "env GOROOT" ]] || exit 9\necho "%s"\nexit "${STUB_GOROOT_EXIT:-0}"\n' \
      "${SCRATCH}/goroot" > "${SCRATCH}/bin/go"
    printf '#!/usr/bin/env bash\n' > "${SCRATCH}/goroot/bin/go"
    printf '#!/usr/bin/env bash\ncommand -v go\n' > "${SCRATCH}/bin/govulncheck"
    chmod +x "${SCRATCH}"/bin/* "${SCRATCH}/goroot/bin/go"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  scan_go_here() (
    export PATH="${SCRATCH}/bin:${PATH}" SCAN_REPORT_DIR="${SCRATCH}/reports"
    # shellcheck source=SCRIPTDIR/../security/scan_lib.sh
    . "${SHELLSPEC_PROJECT_ROOT}/security/scan_lib.sh"
    scan_go
  )
  reported() { cat "${SCRATCH}"/reports/*.sarif; }

  It "gives govulncheck the toolchain's own go, not the one on PATH"
    When call scan_go_here
    The status should be success
    The stderr should include 'wrote '
    The result of function reported should eq "${SCRATCH}/goroot/bin/go"
  End

  It 'fails when the toolchain cannot be asked for'
    export STUB_GOROOT_EXIT=1
    When call scan_go_here
    The status should be failure
    The path "${SCRATCH}/reports/govulncheck-dev-tools.sarif" should not be exist
  End
End
