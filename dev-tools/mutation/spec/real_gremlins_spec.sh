# shellcheck shell=bash
# shellcheck disable=SC2034

# The real pinned gremlins on a tiny module whose only test asserts nothing:
# the stubbed specs can't show that the tool's quirks (a cached coverage run,
# a package main, a package with nothing to mutate) don't turn into scores.
Describe 'mutation.sh with the real gremlins'
  setup() {
    FIXTURE="$(mktemp -d)"
    REPORTS="${FIXTURE}/reports"
    mkdir -p "${FIXTURE}/mod/calc" "${FIXTURE}/mod/cmd/tool" "${FIXTURE}/mod/types" "${FIXTURE}/mod/mutation_baseline"
    printf 'module example.com/mod\n\ngo 1.22\n' > "${FIXTURE}/mod/go.mod"
    printf 'package calc\n\nfunc Add(a, b int) int { return a + b }\n\nfunc Max(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\treturn b\n}\n' > "${FIXTURE}/mod/calc/calc.go"
    printf 'package calc\n\nimport "testing"\n\nfunc TestRuns(t *testing.T) { Add(1, 2); Max(1, 2) }\n' > "${FIXTURE}/mod/calc/calc_test.go"
    printf 'package main\n\nfunc main() { _ = 1 + 2 }\n' > "${FIXTURE}/mod/cmd/tool/main.go"
    printf 'package types\n\ntype T struct{ A int }\n' > "${FIXTURE}/mod/types/types.go"
    printf 'package types\n\nimport "testing"\n\nfunc TestT(t *testing.T) { _ = T{} }\n' > "${FIXTURE}/mod/types/types_test.go"
    export MUTATION_REPORT_DIR="${REPORTS}" MUTATION_WORKERS=2
  }
  cleanup() { rm -rf "${FIXTURE}"; }
  BeforeEach setup
  AfterEach cleanup

  survivors() { cat "${REPORTS}/mod/survivors.txt"; }

  It 'reports the survivors of a test that asserts nothing, again on a warm cache'
    run_twice() {
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --report > /dev/null 2>&1
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --report > /dev/null 2>&1
    }
    When call run_twice
    The status should be success
    The result of function survivors should include './calc/calc.go'
  End

  It 'keeps going past a package with nothing to mutate'
    When run ./mutation.sh "${FIXTURE}/mod" --packages=./types,./calc --report
    The status should be success
    The output should include './types'
    The output should include 'n/a'
    The stderr should include '== gremlins ./calc'
  End

  It 'counts a line only a subpackage tests as not covered, not as a survivor'
    mkdir -p "${FIXTURE}/mod/calc/sub"
    printf 'package calc\n\nfunc Over(a int) bool { return a > 5 }\n' > "${FIXTURE}/mod/calc/over.go"
    printf 'package sub\n\nimport "example.com/mod/calc"\n\nfunc Over() bool { return calc.Over(5) }\n' > "${FIXTURE}/mod/calc/sub/sub.go"
    printf 'package sub\n\nimport "testing"\n\nfunc TestOver(t *testing.T) { Over() }\n' > "${FIXTURE}/mod/calc/sub/sub_test.go"
    When run ./mutation.sh "${FIXTURE}/mod" --packages=./calc --report
    The status should be success
    The output should include './calc'
    The stderr should include '== gremlins ./calc'
    The result of function survivors should include './calc/calc.go'
    The result of function survivors should not include './calc/over.go'
  End

  # i++ made i-- never gets to n, and appends without end.
  It 'counts a mutant that takes memory without end as caught, and ends it'
    mkdir -p "${FIXTURE}/mod/grow"
    printf 'package grow\n\nfunc Fill(n int) [][]byte {\n\tvar out [][]byte\n\tfor i := 0; i != n; i++ {\n\t\tb := make([]byte, 1<<20)\n\t\tfor j := range b {\n\t\t\tb[j] = 1\n\t\t}\n\t\tout = append(out, b)\n\t}\n\treturn out\n}\n' > "${FIXTURE}/mod/grow/grow.go"
    printf 'package grow\n\nimport "testing"\n\nfunc TestFill(t *testing.T) {\n\tif len(Fill(2)) != 2 {\n\t\tt.Fatal("not 2")\n\t}\n}\n' > "${FIXTURE}/mod/grow/grow_test.go"
    export MUTATION_TEST_MEMORY=700M MUTATION_WORKERS=1
    When run ./mutation.sh "${FIXTURE}/mod" --packages=./grow --report
    The status should be success
    The output should match pattern '*./grow *1 *0 *0 *1 *0 *0 *0 *0 *100.0%*'
    The stderr should include '== gremlins ./grow'
  End

  It 'finds the same mutants in two shares as in one'
    printf 'package calc\n\nfunc Less(a, b int) bool { return a < b && a != 0 }\n' > "${FIXTURE}/mod/calc/less.go"
    printf 'package calc\n\nimport "testing"\n\nfunc TestLess(t *testing.T) { Less(1, 2) }\n' > "${FIXTURE}/mod/calc/less_test.go"
    echo './calc 2' > "${FIXTURE}/mod/mutation_baseline/shares.txt"
    whole_and_shares() {
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --report 2> /dev/null | grep '^./calc' > "${FIXTURE}/whole" || return
      cp "${REPORTS}/mod/survivors.txt" "${FIXTURE}/whole_survivors"
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --measure=1/2 2> /dev/null || return
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --measure=2/2 2> /dev/null || return
      ./mutation.sh "${FIXTURE}/mod" --packages=./calc --report --from="${REPORTS}/mod" | grep '^./calc' > "${FIXTURE}/shares" || return
      diff "${FIXTURE}/whole" "${FIXTURE}/shares" && diff "${FIXTURE}/whole_survivors" "${REPORTS}/mod/survivors.txt"
    }
    each_share_has_files() { grep -l file_name "${REPORTS}"/mod/measured/*.json | wc -l | tr -d ' '; }
    When call whole_and_shares
    The status should be success
    The result of function each_share_has_files should eq 2
    The result of function survivors should include './calc/less.go'
  End

  It 'skips package main rather than scoring it 100%'
    When run ./mutation.sh "${FIXTURE}/mod" --packages=./cmd/...,./calc --report
    The status should be success
    The output should not include './cmd/tool'
    The stderr should include 'skipping /cmd/tool'
  End
End
