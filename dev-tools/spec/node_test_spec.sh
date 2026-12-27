# shellcheck shell=bash

Describe 'node_test.sh'
  setup() {
    SCRATCH="$(mktemp -d)"
    mkdir -p "${SCRATCH}/bin" "${SCRATCH}/e2e"
    : > "${SCRATCH}/e2e/a.e2e.ts"
    : > "${SCRATCH}/e2e/b.e2e.ts"
    # shellcheck disable=SC2016 # the stub's own variables
    printf '#!/usr/bin/env bash\necho "node $*"\nexit "${STUB_NODE_EXIT:-0}"\n' > "${SCRATCH}/bin/node"
    chmod +x "${SCRATCH}/bin/node"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  node_test() (
    cd "${SCRATCH}" || exit
    PATH="${SCRATCH}/bin:${PATH}" "${SHELLSPEC_PROJECT_ROOT}/node_test.sh" "$@"
  )

  It 'runs the files, with the options as given'
    When call node_test --test-concurrency=1 e2e/a.e2e.ts '--test-name-pattern=two words' e2e/b.e2e.ts
    The status should be success
    The output should eq 'node --experimental-strip-types --test --test-concurrency=1 e2e/a.e2e.ts --test-name-pattern=two words e2e/b.e2e.ts'
  End

  It "exits as node does"
    export STUB_NODE_EXIT=3
    When call node_test e2e/a.e2e.ts
    The status should eq 3
    The output should include 'node '
  End

  # e2e is a directory: node takes one for a pattern, and finds nothing.
  Parameters
    e2e/a.e2e
    e2e/gone.e2e.ts
    e2e
  End
  It "refuses $1, running none of the others"
    When call node_test e2e/a.e2e.ts "$1" e2e/b.e2e.ts
    The status should eq 2
    The output should eq ''
    The stderr should include "$1: no such test file"
  End

  It 'refuses to run with no file'
    When call node_test --test-concurrency=1
    The status should eq 2
    The stderr should include 'no test file given'
  End
End
