# shellcheck shell=bash
# Parameters rows read as commands to shellcheck.
# shellcheck disable=SC2288

Describe 'gopins.sh'
  BeforeEach scratch_setup
  AfterEach scratch_cleanup

  It 'finds nothing when a pin is the module as the repo has it'
    When run "${GOPINS_SH}"
    The status should be success
    The output should eq ''
    The error should eq ''
  End

  It 'finds a pin whose module was changed and committed since'
    write_file lib/lib.go 'package lib // changed'
    commit_all 'change lib'
    When run "${GOPINS_SH}"
    The status should be success
    The output should eq 'app/go.mod stale-pin example.com/r/lib'
    The error should include 'lib/lib.go'
    The error should include 'GOWORK=off go get example.com/r/lib@<that commit>'
  End

  It 'finds a pin whose module has uncommitted and untracked changes'
    write_file lib/lib.go 'package lib // edited'
    write_file lib/new.go 'package lib'
    When run "${GOPINS_SH}"
    The output should eq 'app/go.mod stale-pin example.com/r/lib'
    The error should include 'lib/lib.go'
    The error should include 'lib/new.go'
  End

  It "ignores a change to a module nested in the pinned one, which its zip leaves out"
    write_file lib/nested/nested.go 'package nested // changed'
    write_file lib/nested/new.go 'package nested'
    commit_all 'change nested'
    When run "${GOPINS_SH}"
    The output should eq ''
    The error should eq ''
  End

  It 'passes once the pin is bumped to the commit holding the change'
    write_file lib/lib.go 'package lib // changed'
    commit_all 'change lib'
    pin "$(pseudo_version HEAD)"
    commit_all 'bump the pin'
    When run "${GOPINS_SH}"
    The output should eq ''
  End

  It "finds a pin on a commit outside HEAD's history"
    git_in switch -q -c side
    write_file lib/lib.go 'package lib // side'
    commit_all 'side'
    side="$(git_in rev-parse HEAD)"
    git_in switch -q main
    pin "$(pseudo_version "${side}")"
    When run "${GOPINS_SH}"
    The output should eq 'app/go.mod unreachable-pin example.com/r/lib'
    The error should include "is not in HEAD's history"
  End

  It 'finds a pin on a commit the repo lacks'
    pin v0.0.0-20260102030100-0123456789ab
    When run "${GOPINS_SH}"
    The output should eq 'app/go.mod unreachable-pin example.com/r/lib'
    The error should include 'commit 0123456789ab'
  End

  It "finds a pseudo-version whose timestamp isn't its commit's"
    pin "v0.0.0-20250101000000-${LIB_COMMIT:0:12}"
    When run "${GOPINS_SH}"
    The output should eq 'app/go.mod bad-pseudo-version example.com/r/lib'
    The error should include 'not 20250101000000'
  End

  Describe 'a pin that is no pseudo-version'
    Parameters
      v1.2.3
      # A tag that only ends like one: the go command looks it up as a tag.
      v1.2.3-foo-20260102030100-0123456789ab
    End
    It "finds $1"
      pin "$1"
      When run "${GOPINS_SH}"
      The output should eq 'app/go.mod bad-pseudo-version example.com/r/lib'
      The error should include "$1 is not a pseudo-version"
    End
  End

  Describe 'the pseudo-version forms that follow a tag'
    Parameters
      'v1.2.4-0.'
      'v1.2.3-pre.0.'
    End
    It "takes ${1}..."
      stamp="$(TZ=UTC git_in show -s --format=%cd --date=format-local:%Y%m%d%H%M%S "${LIB_COMMIT}")"
      pin "${1}${stamp}-${LIB_COMMIT:0:12}"
      When run "${GOPINS_SH}"
      The output should eq ''
      The error should eq ''
    End
  End

  It 'fails, rather than passing, when it cannot read the workspace'
    write_file go.work 'not a go.work'
    When run "${GOPINS_SH}"
    The status should be failure
    The error should be present
  End

  It 'finds a replace of an in-repo module, and leaves out-of-repo ones alone'
    (cd "${REPO}/app" && go mod edit -replace=example.com/r/lib=../lib \
      -require=example.com/other@v1.0.0 -replace=example.com/other=../other)
    When run "${GOPINS_SH}"
    The output should eq 'app/go.mod replace example.com/r/lib'
    The error should include 'replaces example.com/r/lib'
  End

  Describe 'our libraries in other repos'
    KIT=github.com/lowaa/kit

    It 'finds the module on an older version than another requires'
      require_in app "${KIT}" v0.9.0
      require_in lib/nested "${KIT}" v0.13.0
      When run "${GOPINS_SH}"
      The status should be success
      The output should eq "app/go.mod split-version ${KIT}"
      The error should include "app/go.mod: ${KIT} v0.9.0, but lib/nested/go.mod requires v0.13.0"
      The error should include "in app: GOWORK=off go get ${KIT}@v0.13.0"
    End

    It 'finds nothing when every module requires the same version'
      require_in app "${KIT}" v0.13.0
      require_in lib/nested "${KIT}" v0.13.0
      When run "${GOPINS_SH}"
      The output should eq ''
      The error should eq ''
    End

    It 'counts an indirect require, which decides the version as much'
      require_in app "${KIT}" 'v0.12.0 // indirect'
      require_in lib/nested "${KIT}" v0.13.0
      When run "${GOPINS_SH}"
      The output should eq "app/go.mod split-version ${KIT}"
      The error should include 'v0.12.0'
    End

    It 'takes a pre-release as older than its release'
      require_in app "${KIT}" v0.13.0
      require_in lib/nested "${KIT}" v0.13.0-0.20260102030100-0123456789ab
      When run "${GOPINS_SH}"
      The output should eq "lib/nested/go.mod split-version ${KIT}"
      The error should include 'app/go.mod requires v0.13.0'
    End

    It 'leaves third-party libraries alone'
      require_in app example.com/other v1.0.0
      require_in lib/nested example.com/other v1.2.0
      When run "${GOPINS_SH}"
      The output should eq ''
      The error should eq ''
    End
  End

  It 'takes no arguments'
    When run "${GOPINS_SH}" extra
    The status should eq 2
    The error should include 'usage'
  End
End
