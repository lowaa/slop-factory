# shellcheck shell=bash

Describe 'migrations.sh'
  setup() { SCRATCH="$(mktemp -d)"; }
  cleanup() { rm -rf "${SCRATCH}"; }
  BeforeEach setup
  AfterEach cleanup

  # dir NAME LATEST FILE...: a migrations directory with those (empty)
  # files, and LATEST holding LATEST unless it is -.
  dir() {
    local d="${SCRATCH}/$1" latest="$2" f
    shift 2
    mkdir -p "${d}"
    for f in "$@"; do : > "${d}/${f}"; done
    [[ "${latest}" == - ]] || echo "${latest}" > "${d}/LATEST"
  }
  check() { "${SHELLSPEC_PROJECT_ROOT}/migrations.sh" "$@"; }

  It 'passes the repo as it is'
    When call check
    The status should be success
    The stderr should eq ''
  End

  It 'passes numbered migrations with LATEST naming the last'
    dir m 00003_c 00001_a.sql 00002_b.sql 00003_c.sql
    When call check "${SCRATCH}/m"
    The status should be success
    The stderr should eq ''
  End

  It 'orders by number, not by name: 10 is after 9'
    dir m 10_c 9_b.sql 10_c.sql
    When call check "${SCRATCH}/m"
    The status should be success
  End

  It 'fails on two migrations with one number, naming both and the next free one'
    dir m 00003_c 00001_a.sql 00002_ours.sql 00002_theirs.sql 00003_c.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include '00002_ours.sql and 00002_theirs.sql have the same number: renumber yours to the next free one, 00004, and name it in LATEST'
    The stderr should include 'take the next free number just before merging'
  End

  It 'counts 2 and 00002 as one number'
    dir m 00002_b 2_a.sql 00002_b.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include 'have the same number'
  End

  It 'fails on a number left out, naming what is on each side'
    dir m 00005_e 00001_a.sql 00002_b.sql 00005_e.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include '00005_e.sql follows 00002_b.sql: 00003 is missing'
  End

  It 'fails on a LATEST that names an earlier migration'
    dir m 00001_a 00001_a.sql 00002_b.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include "LATEST: says '00001_a', but the last migration is 00002_b.sql: write 00002_b there"
  End

  It 'fails on a missing LATEST'
    dir m - 00001_a.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include 'LATEST: missing'
  End

  It 'fails on a migration without a number'
    dir m 00001_a 00001_a.sql init.sql
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include 'init.sql: a migration is named <number>_<name>.sql'
  End

  # second SQL [TEST]: migrations m whose 00002 is SQL, beside a Go test file
  # holding TEST.
  second() {
    dir m 00002_b 00001_a.sql 00002_b.sql
    printf '%s\n' "$1" > "${SCRATCH}/m/00002_b.sql"
    mkdir -p "${SCRATCH}/sub"
    printf '%s\n' "${2:-}" > "${SCRATCH}/sub/m_test.go"
  }

  Describe 'a migration that moves rows'
    Parameters
      'a copy' $'-- +goose Up\nINSERT INTO b (x)\nSELECT x FROM a;'
      'a copy that ignores conflicts' $'-- +goose Up\nINSERT OR IGNORE INTO b (x) SELECT x FROM a;'
      'a replacing copy' $'-- +goose Up\nreplace into b select x from a;'
      'a copy from a CTE' $'-- +goose Up\nWITH c AS (SELECT x FROM a) INSERT INTO b SELECT x FROM c;'
      'a table made from a query' $'-- +goose Up\nCREATE TABLE b AS\nSELECT x FROM a;'
      'a copy of every column, unspaced' $'-- +goose Up\nINSERT INTO b SELECT* FROM a;'
      'a rename' $'-- +goose Up\nDROP TABLE a; ALTER TABLE b\n  RENAME TO a;'
    End

    It "fails without an upgrade test: $1"
      second "$2" 'open(migrationsUpTo(t, 2)); open(migrationsUpTo(t, 11))'
      When call check "${SCRATCH}/m"
      The status should be failure
      The stderr should include '00002_b.sql: moves rows, but no test upgrades a database that has some: add one that starts from migrationsUpTo(t, 1)'
    End

    It "passes with one: $1"
      second "$2" 'db := open(path, statetest.MigrationsUpTo(t, 1))'
      When call check "${SCRATCH}/m"
      The status should be success
      The stderr should eq ''
    End
  End

  It 'does not count an upgrade test that is commented out'
    second $'-- +goose Up\nINSERT INTO b SELECT x FROM a;' '	// open(migrationsUpTo(t, 1))'
    When call check "${SCRATCH}/m"
    The status should be failure
    The stderr should include '00002_b.sql: moves rows'
  End

  Describe 'a migration that moves none'
    Parameters
      'plain values' $'-- +goose Up\nINSERT INTO b (x) VALUES (1);\nCREATE INDEX i ON b (x);'
      'a renamed column' $'-- +goose Up\nALTER TABLE b RENAME COLUMN x TO y;'
      'only a comment' $'-- +goose Up\n-- INSERT INTO b SELECT x FROM a;\nCREATE TABLE b (x);'
      'only its Down part' $'-- +goose Up\nCREATE TABLE b (x);\n-- +goose Down\nINSERT INTO a SELECT x FROM b;'
    End

    It "needs no upgrade test: $1"
      second "$2"
      When call check "${SCRATCH}/m"
      The status should be success
      The stderr should eq ''
    End
  End

  It 'checks every directory, failing if any fails'
    dir good 00001_a 00001_a.sql
    dir bad 00001_a 00001_a.sql 00002_b.sql
    When call check "${SCRATCH}/good" "${SCRATCH}/bad"
    The status should be failure
    The stderr should include 'bad/LATEST'
    The stderr should not include 'good/'
  End
End
