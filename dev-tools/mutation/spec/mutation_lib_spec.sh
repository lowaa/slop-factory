# shellcheck shell=bash
# Parameters rows read as commands to shellcheck, and the stubs read the
# STUB_ variables an example sets.
# shellcheck disable=SC2215,SC2288,SC2034,SC2329 # SC2329: shellspec calls helpers by name (The result of function ...)

Describe 'mutation_lib.sh'
  Include ./mutation_lib.sh

  timeout_calls() { calls 'timeout '; }

  Describe 'mutation_parse_args'
    It 'takes the project and defaults to a check'
      When call mutation_parse_args proj
      The status should be success
      The variable MUTATION_PROJECT should eq proj
      The variable MUTATION_MODE should eq check
      The variable MUTATION_PACKAGES should eq ''
    End

    Describe 'a mode flag'
    Parameters
      --prune prune
      --rebaseline rebaseline
      --report report
    End
    It "takes $1 as the mode"
      When call mutation_parse_args proj "$1"
      The status should be success
      The variable MUTATION_MODE should eq "$2"
    End
    End

    It 'takes --packages, in any position'
      When call mutation_parse_args --packages=./a,./b/... proj
      The status should be success
      The variable MUTATION_PROJECT should eq proj
      The variable MUTATION_PACKAGES should eq './a,./b/...'
    End

    It 'takes --measure with its share'
      When call mutation_parse_args proj --measure=2/5 --packages=./a
      The status should be success
      The variable MUTATION_MODE should eq measure
      The variable MUTATION_SHARE should eq 2/5
    End

    It 'takes --from, made absolute'
      When call mutation_parse_args proj --prune --from=got
      The status should be success
      The variable MUTATION_MODE should eq prune
      The variable MUTATION_FROM should eq "${PWD}/got"
    End

    Describe 'a mode that compares nothing'
    Parameters
      --plan
      --measure=1/2
    End
    It "refuses $1 with --from"
      When call mutation_parse_args proj "$1" --from=got
      The status should eq 2
      The stderr should include '--from has nothing to give'
    End
    End

    It 'refuses two modes'
      When call mutation_parse_args proj --prune --rebaseline
      The status should eq 2
      The stderr should include 'exclusive'
    End

    It 'requires a project'
      When call mutation_parse_args --report
      The status should eq 2
      The stderr should include 'project directory is required'
    End

    It 'refuses two projects'
      When call mutation_parse_args one two
      The status should eq 2
      The stderr should include 'one project directory only'
    End

    Describe 'a bad argument'
    Parameters
      --packages=
      --frobnicate
      -h
    End
    It "refuses $1"
      When call mutation_parse_args proj "$1"
      The status should eq 2
      The stderr should include 'usage: mutation.sh'
    End
    End
  End

  Describe 'mutation_patterns'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    It 'splits --packages on commas'
      MUTATION_PACKAGES='./a,./b/...'
      When call mutation_patterns "${STUB_PROJECT}"
      The status should be success
      The line 1 of output should eq './a'
      The line 2 of output should eq './b/...'
    End

    It 'reads the default list, without comments or blank lines'
      MUTATION_PACKAGES=''
      printf '%s\n' '# the core' './a  # trailing' '' './b/...' > "${STUB_PROJECT}/mutation_baseline/packages.txt"
      When call mutation_patterns "${STUB_PROJECT}"
      The status should be success
      The output should eq './a
./b/...'
    End

    It 'is an error with neither'
      MUTATION_PACKAGES=''
      When call mutation_patterns "${STUB_PROJECT}"
      The status should eq 2
      The stderr should include 'no --packages'
    End
  End

  Describe 'mutation_env'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    It 'exports each KEY=VALUE, without comments or blank lines'
      printf '%s\n' '# the exploration' 'MUTATION_SPEC_A=1  # trailing' '' 'MUTATION_SPEC_B=x' > "${STUB_PROJECT}/mutation_baseline/env"
      exported() { mutation_env "${STUB_PROJECT}" && echo "${MUTATION_SPEC_A}:${MUTATION_SPEC_B}"; }
      When call exported
      The status should be success
      The output should eq '1:x'
    End

    It 'sets nothing when the project has none'
      When call mutation_env "${STUB_PROJECT}"
      The status should be success
    End

    It 'refuses a line that is not KEY=VALUE'
      printf '%s\n' 'export MUTATION_SPEC_A=1' > "${STUB_PROJECT}/mutation_baseline/env"
      When call mutation_env "${STUB_PROJECT}"
      The status should eq 2
      The stderr should include 'not KEY=VALUE'
    End
  End

  Describe 'mutation_expand'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    It 'names the packages relative to the module, sorted and unique'
      STUB_GO_DIRS="${STUB_PROJECT}/internal/y
${STUB_PROJECT}/internal/x
${STUB_PROJECT}/internal/y"
      When call mutation_expand './internal/...' ./internal/x
      The status should be success
      The output should eq './internal/x
./internal/y'
    End

    It 'warns and skips a directory with a different package name in a ... pattern'
      STUB_GO_NAME=main
      When call mutation_expand './cmd/...'
      The status should be success
      The output should eq ''
      The stderr should include 'skipping /internal/x: its directory is not named for package main'
    End

    It 'refuses an explicit directory with a different package name'
      STUB_GO_NAME=main
      When call mutation_expand ./cmd/tool
      The status should eq 2
      The stderr should include 'not named for package main'
    End

    It 'refuses a pattern that matches nothing, rather than measuring less'
      STUB_GO_LIST_EXIT=1
      When call mutation_expand ./typo
      The status should eq 2
      The stderr should include "'./typo' matches no package"
    End
  End

  Describe 'mutation_shares'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    shares_file() { printf '%s\n' "$@" > "${STUB_PROJECT}/mutation_baseline/shares.txt"; }

    It 'is 1 without a list'
      When call mutation_shares "${STUB_PROJECT}" ./internal/x
      The output should eq 1
    End

    It 'is the package'"'"'s own count, 1 when it is not listed'
      shares_file '# slow ones' './internal/x/sub 9' './internal/x 3 # by file'
      both() { mutation_shares "${STUB_PROJECT}" ./internal/x; mutation_shares "${STUB_PROJECT}" ./internal/y; }
      When call both
      The output should eq '3
1'
    End

    Describe 'refuses'
    Parameters
      './internal/x'
      './internal/x 0'
      './internal/x many'
      './internal/x 3 4'
    End
    It "$1"
      shares_file "$1"
      When call mutation_shares "${STUB_PROJECT}" ./internal/x
      The status should eq 2
      The stderr should include 'not a count of shares'
    End
    End
  End

  Describe 'mutation_workers'
    It 'is the override when given'
      MUTATION_WORKERS=7
      When call mutation_workers
      The output should eq 7
    End

    It 'is at most 4 by default'
      MUTATION_WORKERS=''
      When call mutation_workers
      The output should match pattern '[1-4]'
    End
  End

  Describe 'mutation_cap'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    It 'is timeout(1) with the cap, and a kill after the grace'
      When call mutation_cap 99
      The output should eq "timeout
-k
30
99"
    End
  End

  Describe 'mutation_test_time'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    Describe 'reads the ok line'
    Parameters
      'ok  \tm/x\t12.345s\tcoverage: 1.0% of statements' 12.345s
      'noise\nok  \tm/x\t0.004s' 0.004s
      'ok  \tm/x\t0.000s\tcoverage: 1.0% of statements' 1ms
      '?   \tm/x\t[no test files]' 1ms
      '\tm/x\t\tcoverage: 0.0% of statements' 1ms
    End
    It "as $2"
      printf '%b\n' "$1" > "${SCRATCH}/go.log"
      When call mutation_test_time "${SCRATCH}/go.log"
      The output should eq "$2"
    End
    End

    Describe 'fails, rather than guess a timeout, on'
    Parameters
      'ok  \tm/x\t(cached)'
      'something else entirely'
    End
    It "$1"
      printf '%b\n' "$1" > "${SCRATCH}/go.log"
      When call mutation_test_time "${SCRATCH}/go.log"
      The status should eq 1
      The stderr should include 'no test time'
    End
    End
  End

  Describe 'mutation_now_us'
    It 'is the wall clock in microseconds'
      When call mutation_now_us
      The output should match pattern '1[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]'
    End
  End

  Describe 'mutation_rel and mutation_slug'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    It 'names a project in the repo by its path from the root'
      When call mutation_rel "${MUTATION_ROOT}/slop-bot/sub"
      The output should eq 'slop-bot/sub'
    End

    It 'names a checkout elsewhere by its base name'
      When call mutation_rel /elsewhere/slop-bot
      The output should eq 'slop-bot'
    End

    It 'makes the slug of a nested project'
      When call mutation_slug "${MUTATION_ROOT}/slop-bot/sub"
      The output should eq 'slop-bot-sub'
    End
  End

  Describe 'mutation_go'
    BeforeEach stub_setup
    AfterEach stub_cleanup

    project() { echo "${STUB_PROJECT}"; }
    gremlins_calls() { calls 'gremlins '; }
    go_build_calls() { calls 'go build'; }
    go_test_calls() { calls 'go test'; }
    mutation_calls() { calls 'mutation '; }
    env_calls() { calls 'gremlins-env '; }
    all_calls() { cat "${STUB_LOG}"; }
    build_gowork() { calls 'GOWORK='; }

    It 'runs gremlins on each package alone, with bounded timeouts, then summarises'
      MUTATION_WORKERS=2
      When run mutation_go "$(project)" --packages=./internal/x,./internal/y
      The status should be success
      The stderr should include '== gremlins ./internal/x'
      The result of function gremlins_calls should match pattern \
        '*gremlins unleash --workers 2 --timeout-coefficient 10 --timeout-min 60s --confirm-kills=0 --test-memory-limit 2G * --coverage-profile *.cover --coverage-elapsed 2.500s -o *.json ./internal/x*'
      The result of function gremlins_calls should match pattern \
        '*--coverage-elapsed 2.500s -o *.json ./internal/y'
      The result of function mutation_calls should match pattern \
        "mutation summarize --project $(project) --mode check --prune-cmd dev-tools/mutation/mutation.sh proj --prune --result ./internal/x=*.json --result ./internal/y=*.json"
    End

    It 'runs gremlins with the project env file exported'
      printf '%s\n' 'MUTATION_SPEC_SWITCH=1' > "$(project)/mutation_baseline/env"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function env_calls should include 'MUTATION_SPEC_SWITCH=1'
    End

    It 'times the package'"'"'s own tests alone, for gremlins to scale each mutant'"'"'s timeout from'
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function go_test_calls should match pattern 'go test -coverpkg ./internal/x -coverprofile *.cover ./internal/x'
    End

    It 'caps the coverage run and gremlins, at 2h by default'
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function timeout_calls should eq 'timeout -k 30 7200
timeout -k 30 7199'
    End

    It 'caps each package run as overridden'
      MUTATION_PACKAGE_TIMEOUT=42
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function timeout_calls should eq 'timeout -k 30 42
timeout -k 30 41'
    End

    It 'gives gremlins what the coverage run left of the cap'
      MUTATION_PACKAGE_TIMEOUT=42
      STUB_GO_TEST_SLEEP=2
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function timeout_calls should eq 'timeout -k 30 42
timeout -k 30 39'
    End

    It 'counts a package whose coverage run used the whole cap as cut off'
      MUTATION_PACKAGE_TIMEOUT=1
      STUB_GO_TEST_SLEEP=1.2
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include './internal/x was cut off at 1s'
      The result of function gremlins_calls should eq ''
    End

    It 'says when the cap cut a package off, and how far it got'
      MUTATION_PACKAGE_TIMEOUT=42
      STUB_TIMEOUT_EXIT=124
      STUB_GREMLINS_SAY='
      KILLED CONDITIONALS_NEGATION at a.go:1:2
       LIVED CONDITIONALS_NEGATION at a.go:3:4
RUN TIMED OUT CONDITIONALS_NEGATION at a.go:3:9
 NOT COVERED CONDITIONALS_NEGATION at a.go:5:6'
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include './internal/x was cut off at 42s (MUTATION_PACKAGE_TIMEOUT), 3 mutants decided'
      The stderr should include 'not measured: ./internal/x'
    End

    It 'names every mutator, on or off, so an upgrade cannot change the set'
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function gremlins_calls should include '--arithmetic-base=true --conditionals-boundary=true --conditionals-negation=true --increment-decrement=true --invert-negatives=true --invert-assignments=true --invert-bitwise=false --invert-bwassign=true --invert-logical=true --invert-loopctrl=false --remove-self-assignments=true --test-selection'
    End

    It 'mutates only the files directly in the package, not its subdirectories'
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function gremlins_calls should include ' --exclude-files / '
    End

    It 'overrides the timeout coefficient'
      MUTATION_TIMEOUT_COEFFICIENT=4
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function gremlins_calls should include '--timeout-coefficient 4'
    End

    It 'takes the default packages from the project'
      printf '%s\n' './internal/x' > "$(project)/mutation_baseline/packages.txt"
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)"
      The status should be success
      The stderr should include '== gremlins ./internal/x'
      The result of function gremlins_calls should match pattern '*unleash*./internal/x'
    End

    It 'passes the mode through, and the CLIs exit status'
      STUB_MUTATION_EXIT=1
      When run mutation_go "$(project)" --prune --packages=./internal/x
      The status should eq 1
      The stderr should include 'gremlins'
      The result of function mutation_calls should include '--mode prune'
    End

    It 'writes no report unless asked'
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function mutation_calls should not include '--report-dir'
    End

    It 'writes the report to a directory per project for --report'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      When run mutation_go "$(project)" --report --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function mutation_calls should include "--mode report"
      The result of function mutation_calls should include "--report-dir ${SCRATCH}/reports/proj"
    End

    It 'also writes it from a check when the directory is set explicitly'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function mutation_calls should include "--mode check"
      The result of function mutation_calls should include "--report-dir ${SCRATCH}/reports/proj"
    End

    It 'fails at a failing gremlins, showing its output, with nothing to summarise'
      STUB_GREMLINS_EXIT=1
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include './internal/x couldn'"'"'t be measured'
      The stderr should include 'gremlins output for the log'
      The result of function mutation_calls should eq ''
    End

    It 'carries on past a package it cannot measure, summarises the rest, and still fails'
      STUB_GO_DIRS="$(project)/internal/x
$(project)/internal/y"
      # The stub can't tell packages apart, so x fails by its own stub.
      cat > "${SCRATCH}/bin/gremlins_x" << 'EOF'
#!/usr/bin/env bash
for a in "$@"; do last="$a"; done
[[ "${last}" != ./internal/x ]] || { echo "x broke"; exit 1; }
exec "${MUTATION_GREMLINS_REAL}" "$@"
EOF
      chmod +x "${SCRATCH}/bin/gremlins_x"
      export MUTATION_GREMLINS_REAL="${MUTATION_GREMLINS_BIN}" MUTATION_GREMLINS_BIN="${SCRATCH}/bin/gremlins_x"
      When run mutation_go "$(project)" --packages=./internal/x,./internal/y
      The status should eq 2
      The stderr should include './internal/x couldn'"'"'t be measured'
      The stderr should include '== gremlins ./internal/y'
      The stderr should include 'not measured: ./internal/x'
      The result of function mutation_calls should include '--result ./internal/y='
      The result of function mutation_calls should not include '--result ./internal/x='
    End

    It 'runs no mutant of a package whose tests fail'
      STUB_GO_TEST_EXIT=1
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include 'the tests of ./internal/x failed before any mutant was run'
      The result of function gremlins_calls should eq ''
    End

    It 'keeps each package'"'"'s log in the report directory'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      STUB_GREMLINS_EXIT=1
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include "couldn't be measured"
      The contents of file "${SCRATCH}/reports/proj/logs/__internal_x.log" should include 'gremlins output for the log'
    End

    It 'kills what gremlins leaves behind, and passes it no lock'
      STUB_GREMLINS_ORPHAN=1
      orphan_alive() { kill -0 "$(cat "${STUB_LOG}.orphan")" 2> /dev/null && echo alive || echo gone; }
      exec {lockfd}> "${SCRATCH}/lock"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function orphan_alive should eq gone
      The contents of file "${STUB_LOG}.fds" should not include "${SCRATCH}/lock"
    End

    It 'kills what gremlins leaves behind when mutation.sh is terminated mid-run'
      STUB_GREMLINS_ORPHAN=1
      export STUB_READY="${SCRATCH}/ready"
      mkfifo "${STUB_READY}"
      orphan_alive() { kill -0 "$(cat "${STUB_LOG}.orphan")" 2> /dev/null && echo alive || echo gone; }
      # The script's own pid alone, as timeout(1) signals it.
      terminated() {
        bash ./mutation.sh "$(project)" --packages=./internal/x 2> /dev/null &
        local pid=$! rc=0
        read -r < "${STUB_READY}"
        kill -TERM "${pid}"
        wait "${pid}" || rc=$?
        echo "${rc}"
      }
      When call terminated
      The output should eq 143
      The result of function orphan_alive should eq gone
    End

    It 'treats gremlins finding no mutants as an empty report'
      STUB_GREMLINS_WRITE=0
      STUB_GREMLINS_SAY='No results to report'
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function mutation_calls should include '--result ./internal/x='
    End

    It 'runs gremlins without go.work and without the test cache'
      GOFLAGS=-v
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function env_calls should include 'GOWORK=off GOFLAGS=-v -count=1'
      The result of function env_calls should match pattern "*TMPDIR=*/t GREMLINS_CACHE_DIR=*/cache"
    End

    It 'stops when gremlins writes no report'
      STUB_GREMLINS_WRITE=0
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include 'wrote no report for ./internal/x'
      The result of function mutation_calls should eq ''
    End

    It 'refuses a missing project directory before running anything'
      When run mutation_go "${SCRATCH}/nope" --packages=./internal/x
      The status should eq 2
      The stderr should include 'no project directory'
      The result of function all_calls should eq ''
    End

    It 'refuses a directory that is not a Go module'
      rm "$(project)/go.mod"
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include 'has no go.mod'
      The result of function all_calls should eq ''
    End

    It 'refuses a bad argument before running anything'
      When run mutation_go "$(project)" --prune --report
      The status should eq 2
      The stderr should include 'exclusive'
      The result of function all_calls should eq ''
    End

    It 'builds the pinned gremlins and its CLI against its own go.sum when none is given'
      unset MUTATION_BIN MUTATION_GREMLINS_BIN
      unset GOWORK
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The result of function go_build_calls should match pattern '*go build -o */gremlins github.com/go-gremlins/gremlins/cmd/gremlins*'
      The result of function go_build_calls should include './cmd/mutation'
      The result of function build_gowork should eq 'GOWORK=off
GOWORK=off'
    End

    It 'stops when a tool does not build'
      unset MUTATION_BIN MUTATION_GREMLINS_BIN
      STUB_GO_BUILD_EXIT=1
      When run mutation_go "$(project)" --packages=./internal/x
      The status should eq 2
      The stderr should include 'building gremlins failed'
      The result of function gremlins_calls should eq ''
    End

    It 'plans a share per package, and as many as shares.txt says, running nothing'
      echo './internal/x 2' > "$(project)/mutation_baseline/shares.txt"
      When run mutation_go "$(project)" --plan --packages=./internal/...
      The status should be success
      The output should eq '[{"project":"proj","package":"./internal/x","share":"1/2"},{"project":"proj","package":"./internal/x","share":"2/2"},{"project":"proj","package":"./internal/y","share":"1/1"}]'
      The result of function gremlins_calls should eq ''
      The result of function mutation_calls should eq ''
    End

    It 'fails a plan it cannot make'
      echo './internal/y none' > "$(project)/mutation_baseline/shares.txt"
      When run mutation_go "$(project)" --plan --packages=./internal/...
      The status should eq 2
      The output should not include '/y'
      The stderr should include 'not a count of shares'
    End

    It 'measures one share, leaving out the files of the others, and compares nothing'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      STUB_MUTATION_EXCLUDES='^(b\.go)$'
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --measure=2/3 --packages=./internal/x
      The status should be success
      The stderr should include '== gremlins ./internal/x (share 2/3)'
      The result of function gremlins_calls should include ' --exclude-files / --exclude-files ^(b\.go)$ '
      The result of function mutation_calls should eq 'mutation excludes ./internal/x 2/3'
      The path "${SCRATCH}/reports/proj/measured/internal__x.2-of-3.json" should be file
      The path "${SCRATCH}/reports/proj/logs/__internal_x.2-of-3.log" should be file
    End

    It 'leaves no result of a share it could not measure'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      STUB_GREMLINS_EXIT=1
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --measure=2/3 --packages=./internal/x
      The status should eq 2
      The stderr should include 'not measured: ./internal/x (share 2/3)'
      The path "${SCRATCH}/reports/proj/measured" should not be exist
    End

    It 'refuses a share the CLI does'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      STUB_MUTATION_EXIT=2
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --measure=4/3 --packages=./internal/x
      The status should eq 2
      The result of function gremlins_calls should eq ''
    End

    It 'measures a share of one package only'
      MUTATION_REPORT_DIR="${SCRATCH}/reports"
      When run mutation_go "$(project)" --measure=1/2 --packages=./internal/...
      The status should eq 2
      The stderr should include '--measure takes one package, got 2'
    End

    It 'measures nothing with nowhere to leave the result'
      STUB_GO_DIRS="$(project)/internal/x"
      When run mutation_go "$(project)" --measure=1/2 --packages=./internal/x
      The status should eq 2
      The stderr should include 'needs MUTATION_REPORT_DIR'
    End

    Describe 'from shares already measured'
      measured() {
        mkdir -p "${SCRATCH}/got/measured"
        for f in "$@"; do echo '{}' > "${SCRATCH}/got/measured/$f.json"; done
        echo './internal/x 2' > "$(project)/mutation_baseline/shares.txt"
      }

      It 'summarises every share of each package, without gremlins'
        measured internal__x.1-of-2 internal__x.2-of-2 internal__y.1-of-1
        When run mutation_go "$(project)" --prune --from="${SCRATCH}/got" --packages=./internal/...
        The status should be success
        The result of function gremlins_calls should eq ''
        The result of function go_build_calls should eq ''
        The result of function mutation_calls should include "--mode prune"
        The result of function mutation_calls should include "--result ./internal/x=${SCRATCH}/got/measured/internal__x.1-of-2.json --result ./internal/x=${SCRATCH}/got/measured/internal__x.2-of-2.json --result ./internal/y=${SCRATCH}/got/measured/internal__y.1-of-1.json"
      End

      It 'scores no package with a share missing, scores the rest, and fails'
        measured internal__x.1-of-2 internal__y.1-of-1
        When run mutation_go "$(project)" --from="${SCRATCH}/got" --packages=./internal/...
        The status should eq 2
        The stderr should include 'not measured: ./internal/x (share 2/2)'
        The result of function mutation_calls should not include './internal/x='
        The result of function mutation_calls should include '--result ./internal/y='
      End

      It 'counts no shares of another split'
        measured internal__x.1-of-3 internal__x.2-of-3 internal__x.3-of-3 internal__y.1-of-1
        When run mutation_go "$(project)" --from="${SCRATCH}/got" --packages=./internal/...
        The status should eq 2
        The stderr should include 'not measured: ./internal/x (share 1/2) ./internal/x (share 2/2)'
      End
    End

    It 'removes its scratch directory'
      When run mutation_go "$(project)" --packages=./internal/x
      The status should be success
      The stderr should include 'gremlins'
      The path "$(calls 'mutation summarize' | sed -E 's/.*--result [^=]+=(.*)\/[^/]+\.json.*/\1/')" should not be exist
    End
  End

  Describe 'the pinned tool'
    It 'has no mutator the script does not name'
      named() { printf '%s\n' "${MUTATION_MUTATORS[@]}" | sed 's/^--//; s/=.*//' | sort; }
      # A mutator's flag reads: --invert-logical[=true|false]  enable "INVERT_LOGICAL" mutants
      # Go says what it downloads on stderr; a real failure leaves the list empty.
      offered() { GOWORK=off go tool gremlins unleash --help 2> /dev/null | sed -n 's/^ *--\([a-z-]*\).* enable "[A-Z_]*" mutants.*/\1/p' | sort; }
      When call offered
      The output should eq "$(named)"
    End

    It 'is a tool directive in go.mod'
      When run grep -c '^tool github.com/go-gremlins/gremlins/cmd/gremlins$' go.mod
      The output should eq 1
    End
  End
End
