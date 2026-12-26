# shellcheck shell=bash

# review.sh's choice of .env, with the reviewer stubbed.
Describe 'review.sh'
  BeforeEach checkout_setup
  AfterEach checkout_cleanup

  It "puts the go toolchain's own directory first on the reviewer's PATH, as go run does"
    When run "${MAIN}/slop-review/review.sh"
    The status should be success
    The result of function reviewer_first_path should eq '/stub/goroot/bin'
  End

  Describe 'the .env it passes slop-review'
    It "is its own checkout's"
      : > "${MAIN}/.env"
      When run "${MAIN}/slop-review/review.sh"
      The status should be success
      The result of function env_file_args should eq "--env-file=${MAIN}/.env"
    End

    It "is the main worktree's in a linked worktree, which has no copy of the git-ignored file"
      : > "${MAIN}/.env"
      When run "${LINKED}/slop-review/review.sh"
      The status should be success
      The result of function env_file_args should eq "--env-file=${MAIN}/.env"
    End

    It "is a linked worktree's own, if it has one"
      : > "${MAIN}/.env"
      : > "${LINKED}/.env"
      When run "${LINKED}/slop-review/review.sh"
      The status should be success
      The result of function env_file_args should eq "--env-file=${LINKED}/.env"
    End

    It "is never the reviewed repository's"
      reviewed="${SCRATCH}/reviewed"
      mkdir -p "${reviewed}"
      git -C "${reviewed}" init -q
      : > "${reviewed}/.env"
      review_from_reviewed() { cd "${reviewed}" && "${MAIN}/slop-review/review.sh"; }
      When run review_from_reviewed
      The status should be success
      The result of function env_file_args should eq ''
    End

    It 'is left out when there is none'
      When run "${MAIN}/slop-review/review.sh"
      The status should be success
      The result of function env_file_args should eq ''
    End

    It "comes before the caller's arguments, so an explicit --env-file wins"
      : > "${MAIN}/.env"
      When run "${MAIN}/slop-review/review.sh" --env-file=/elsewhere/.env
      The status should be success
      The result of function env_file_args should eq "--env-file=${MAIN}/.env
--env-file=/elsewhere/.env"
    End

    It 'is passed to the label subcommand too, after its name'
      : > "${MAIN}/.env"
      When run "${MAIN}/slop-review/review.sh" label some-id --verdict=confirmed
      The status should be success
      The result of function reviewer_args should eq "label
--env-file=${MAIN}/.env
some-id
--verdict=confirmed"
    End
  End
End

Describe 'a SIGTERM to the PID of'
  BeforeEach built_checkout_setup
  AfterEach checkout_cleanup

  Parameters
    review.sh
    bench.sh
  End

  It "$1 reaches the command it runs"
    When call terminate_once_started "${MAIN}/slop-review/$1"
    The output should eq 'stopped'
  End
End
