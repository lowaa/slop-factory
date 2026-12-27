# shellcheck shell=bash
# shellspec's DSL reads as commands and assignments to shellcheck, and the
# STUB_*, GORACE and SKIP_GO_TESTS assignments are read by the stubs.
# shellcheck disable=SC1007,SC2034,SC2037,SC2215,SC2288

Describe 'test_lib.sh'
  Include ./test_lib.sh

  Describe 'test_go'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    project() { echo "${SCRATCH}/repo/proj"; }

    It 'lints, format-checks, vets and tests every package, inheriting the workspace'
      When call test_go "$(project)" --
      The status should be success
      The result of function calls should eq \
        "lint ${SCRATCH}/repo/proj GOWORK=unset
gofmt -l . GOWORK=unset
go vet ./... GOWORK=unset GOOS=unset GORACE=unset
go test -race ./... GOWORK=unset GOOS=unset GORACE=unset"
    End

    It 'replaces ./... with the given go-test arguments'
      When call test_go "$(project)" -- -run TestX ./internal/y
      The status should be success
      The result of function calls should include \
        'go test -race -run TestX ./internal/y'
      The result of function calls should not include \
        'go test -race ./... -run TestX'
    End

    It 'runs GOWORK=off for gofmt, vet and the tests, but not the linter'
      When call test_go "$(project)" gowork=off --
      The status should be success
      The result of function calls should eq \
        "lint ${SCRATCH}/repo/proj GOWORK=unset
gofmt -l . GOWORK=off
go vet ./... GOWORK=off GOOS=unset GORACE=unset
go test -race ./... GOWORK=off GOOS=unset GORACE=unset"
    End

    It 'vets each GOOS in vet=, in order'
      When call test_go "$(project)" vet=linux,darwin --
      The status should be success
      The result of function calls should eq \
        "lint ${SCRATCH}/repo/proj GOWORK=unset
gofmt -l . GOWORK=unset
go vet ./... GOWORK=unset GOOS=linux GORACE=unset
go vet ./... GOWORK=unset GOOS=darwin GORACE=unset
go test -race ./... GOWORK=unset GOOS=unset GORACE=unset"
    End

    It 'keeps an existing GORACE'
      GORACE=existing
      When call test_go "$(project)" gorace=atexit_sleep_ms=0 --
      The status should be success
      The result of function calls should include \
        'go test -race ./... GOWORK=unset GOOS=unset GORACE=existing'
    End

    It 'defaults GORACE when it is unset'
      When call test_go "$(project)" gorace=atexit_sleep_ms=0 --
      The status should be success
      The result of function calls should include \
        'go test -race ./... GOWORK=unset GOOS=unset GORACE=atexit_sleep_ms=0'
    End

    It 'skips go test when the skip variable is 1, after lint, format and vet'
      SKIP_GO_TESTS=1
      When call test_go "$(project)" skip=SKIP_GO_TESTS --
      The status should be success
      The stderr should include 'SKIP_GO_TESTS=1: skipping go test'
      The result of function calls should not include 'go test'
      The result of function calls should include \
        'go vet ./... GOWORK=unset GOOS=unset GORACE=unset'
    End

    It 'runs go test when the skip variable is not 1'
      SKIP_GO_TESTS=0
      When call test_go "$(project)" skip=SKIP_GO_TESTS --
      The status should be success
      The result of function calls should include \
        'go test -race ./... GOWORK=unset GOOS=unset GORACE=unset'
    End

    It 'fails on an unformatted file, before vet and the tests'
      STUB_GOFMT_OUTPUT='internal/x.go'
      When call test_go "$(project)" --
      The status should be failure
      The stderr should include 'gofmt needed:'
      The result of function calls should not include 'go vet'
      The result of function calls should not include 'go test'
    End

    It 'fails when the toolchain cannot be asked for its gofmt'
      STUB_GOROOT_EXIT=1
      When call test_go "$(project)" --
      The status should be failure
      The result of function calls should not include 'go vet'
    End

    It 'fails on a linter failure, running nothing else'
      STUB_LINT_EXIT=1
      When call test_go "$(project)" --
      The status should be failure
      The result of function calls should not include 'gofmt'
    End

    It 'fails on a vet failure, before the tests'
      STUB_VET_EXIT=1
      When call test_go "$(project)" --
      The status should be failure
      The result of function calls should not include 'go test'
    End

    It 'fails on a go test failure'
      STUB_GO_TEST_EXIT=1
      When call test_go "$(project)" --
      The status should be failure
      The result of function calls should include 'go test -race ./...'
    End

    Describe 'a bad call'
    Parameters
      --frobnicate
      gowork=on --
      vet= --
      skip= --
      a b --
      --
    End
    It "refuses $1"
      When call test_go "$@"
      The status should eq 2
      The stderr should include 'usage: test_go'
    End
    End

    It 'refuses an empty gorace='
      When call test_go "$(project)" gorace= --
      The status should eq 2
      The stderr should include 'usage: test_go'
    End

    It 'refuses a skip= that is not a shell variable name'
      When call test_go "$(project)" skip=1bad --
      The status should eq 2
      The stderr should include 'usage: test_go'
    End

    It 'refuses a directory that does not exist'
      When call test_go "${SCRATCH}/nope" --
      The status should eq 2
      The stderr should include 'is not a directory'
    End
  End
End
