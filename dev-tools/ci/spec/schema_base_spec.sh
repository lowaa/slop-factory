# shellcheck shell=bash

Describe 'schema_base.sh'
  # A remote whose main gained a commit after the pull request's merge into
  # it was made: BASE, the main that merge was with, then NEWEST.
  setup() {
    SCRATCH="$(mktemp -d)"
    REMOTE="${SCRATCH}/remote"
    git init -q -b main "${REMOTE}"
    commit first
    git_in "${REMOTE}" checkout -q -b change
    commit change
    git_in "${REMOTE}" checkout -q main
    commit base
    BASE="$(git -C "${REMOTE}" rev-parse HEAD)"
    git_in "${REMOTE}" checkout -q -b merge
    git_in "${REMOTE}" merge -q --no-ff -m merge change
    git_in "${REMOTE}" checkout -q main
    commit newest
    NEWEST="$(git -C "${REMOTE}" rev-parse HEAD)"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  commit() {
    echo "$1" > "${REMOTE}/$1"
    git_in "${REMOTE}" add "$1"
    git_in "${REMOTE}" commit -q -m "$1"
  }
  # checkout BRANCH [CLONE OPTION...]: a clone of the remote on BRANCH.
  checkout() {
    local branch="$1"
    shift
    git clone -q "$@" --branch "${branch}" "file://${REMOTE}" "${SCRATCH}/checkout"
  }
  base() (
    cd "${SCRATCH}/checkout" || exit
    "${SHELLSPEC_PROJECT_ROOT}/schema_base.sh"
  )
  # The base must be there to read, not only named.
  readable() { git -C "${SCRATCH}/checkout" cat-file -t "${BASE}^{tree}"; }

  It "compares a pull request's one-commit checkout with its own base, not the newest main"
    export GITHUB_EVENT_NAME=pull_request
    checkout merge --depth=1
    When call base
    The status should be success
    The output should eq "${BASE}"
    The result of function readable should eq tree
  End

  It 'compares a full checkout with the merge base'
    checkout merge
    When call base
    The status should be success
    The output should eq "${BASE}"
  End

  # Its first parent is then the branch's own, not main's.
  It 'takes no other merge commit for a pull request'
    checkout merge --depth=1
    When call base
    The status should be success
    The output should eq "${NEWEST}"
    The stderr should include 'no merge base with main'
  End

  It 'takes no plain commit for a merge'
    export GITHUB_EVENT_NAME=pull_request
    checkout change --depth=1
    When call base
    The status should be success
    The output should eq "${NEWEST}"
    The stderr should include 'no merge base with main'
  End
End
