# shellcheck shell=bash

# Every run gets a scratch HOME, so a broken `clean` can only delete that.
Describe 'dev.sh clean'
  setup() {
    SCRATCH="$(cd "$(mktemp -d)" && pwd -P)"
    FAKE_HOME="${SCRATCH}/home/me"
    mkdir -p "${FAKE_HOME}/docs"
    echo keep > "${FAKE_HOME}/docs/precious"
  }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach 'setup'
  AfterEach 'cleanup'

  # GOCACHE is set so dev.sh needn't ask go, which would set itself up in
  # the scratch HOME.
  run_dev() { # run_dev SCRIPT ROOT ARGS...: SCRIPT with ROOT as its SLOP_DEV_ROOT
    local script="$1" root="$2"
    shift 2
    HOME="${FAKE_HOME}" GOCACHE="${SCRATCH}/gocache" SLOP_DEV_ROOT="${root}" "${script}" "$@"
  }
  dev() { run_dev "${DEV_SH}" "$@"; }
  make_root() { dev "$1" env true 2> /dev/null; }
  precious() { [[ -f "${FAKE_HOME}/docs/precious" ]]; }

  It 'deletes a dev root it made'
    make_root "${FAKE_HOME}/dev"
    When run dev "${FAKE_HOME}/dev" clean
    The status should be success
    The path "${FAKE_HOME}/dev" should not be exist
    Assert precious
  End

  It 'deletes the default root when SLOP_DEV_ROOT is unset'
    make_root ''
    When run dev '' clean
    The status should be success
    The path "${FAKE_HOME}/slop-bot/dev" should not be exist
    The path "${FAKE_HOME}/slop-bot" should be directory
  End

  It 'deletes a dev root made before the marker'
    make_root "${FAKE_HOME}/dev"
    rm "${FAKE_HOME}/dev/.slop-dev-root"
    make_root "${FAKE_HOME}/dev"
    When run dev "${FAKE_HOME}/dev" clean
    The status should be success
    The path "${FAKE_HOME}/dev" should not be exist
  End

  It 'refuses one made before the marker that holds something else too'
    make_root "${FAKE_HOME}/dev"
    rm "${FAKE_HOME}/dev/.slop-dev-root"
    echo keep > "${FAKE_HOME}/dev/notes"
    make_root "${FAKE_HOME}/dev"
    When run dev "${FAKE_HOME}/dev" clean
    The status should be failure
    The error should include 'no .slop-dev-root'
    The path "${FAKE_HOME}/dev/notes" should be exist
  End

  It 'has nothing to do when there is no dev root'
    When run dev "${FAKE_HOME}/dev" clean
    The status should be success
    The error should include 'nothing to clean'
  End

  Describe 'refuses, even with the marker there,'
    Parameters
      'the home folder' "/home/me"
      'the home folder with a slash after it' "/home/me/"
      'the home folder through one of its own' "/home/me/docs/.."
      'a link to the home folder' "/link"
      'a folder above the home folder' "/home"
    End

    It "$1"
      ln -s "${FAKE_HOME}" "${SCRATCH}/link"
      touch "${FAKE_HOME}/.slop-dev-root" "${SCRATCH}/home/.slop-dev-root"
      When run dev "${SCRATCH}$2" clean
      The status should be failure
      The error should include 'refusing to clean'
      Assert precious
    End
  End

  It 'refuses a folder above its own checkout'
    mkdir -p "${SCRATCH}/repo/slop-bot" "${SCRATCH}/repo/dev-tools"
    cp "${DEV_SH}" "${SCRATCH}/repo/slop-bot/dev.sh"
    cp "${SHELLSPEC_PROJECT_ROOT}/../dev-tools/require_bash.sh" "${SCRATCH}/repo/dev-tools/"
    touch "${SCRATCH}/repo/.slop-dev-root"
    When run run_dev "${SCRATCH}/repo/slop-bot/dev.sh" "${SCRATCH}/repo" clean
    The status should be failure
    The error should include 'refusing to clean'
    The path "${SCRATCH}/repo/slop-bot/dev.sh" should be exist
  End

  It 'refuses a folder it did not make, though it has been a dev root since'
    make_root "${FAKE_HOME}/docs"
    When run dev "${FAKE_HOME}/docs" clean
    The status should be failure
    The error should include 'no .slop-dev-root'
    Assert precious
  End
End
