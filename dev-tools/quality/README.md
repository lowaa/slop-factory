# Quality

Each project has a `quality.sh` beside its `test.sh` and `scan.sh`. It
measures the project as a whole and ratchets the numbers against committed
baselines in `<project>/quality_baseline/`, so a measure can improve but
never quietly get worse.

lint is the per-finding gate ("this function is too complex", "this code is
dead"), with its own ratchet (`dev-tools/lint/README.md`). `quality.sh` owns
the numbers: coverage, the complexity distribution, and test time. Neither
runs the other's checks.

## Before pushing

```sh
slop-bot/quality.sh                    # check: fails on a regression or an unrecorded package
slop-bot/quality.sh --sync             # a package is new, moved or gone: record it
slop-bot/quality.sh --report           # the full reports, to quality-reports/slop-bot/
```

| Flag | |
| --- | --- |
| (none) | check: fail on any regression, naming the package or measure and both values, and on a package that is new or gone but not recorded |
| `--sync` | record the packages that are new (at the floor) or gone, and move nothing else; still fails on a regression |
| `--prune` | tighten each baseline where its measure improved; never loosens, and still fails on a regression. The weekly run does it, not pull requests (see [Who records an improvement](#who-records-an-improvement)) |
| `--rebaseline` | rewrite the baselines from the current values. Deliberate: its commit says why |
| `--report` | write the full reports to `${QUALITY_REPORT_DIR:-<repo>/quality-reports}/<project-slug>/`, and print the comparison; never fails |
| `--only=MEASURE[,MEASURE]` | of `coverage`, `complexity`, `testtime` (default all three) |
| `--runs=N` | run the suite N times; coverage counts only what every run covers (see [Coverage that timing moves](#coverage-that-timing-moves)). Default: `quality_baseline/coverage_runs` for `--sync`, `--prune` and `--rebaseline`, else 1 |
| `--coverprofile=FILE` | reuse a cover profile rather than running the tests; repeatable, merged. Test time is then skipped |
| `--coverdir=DIR` | merge a `GOCOVERDIR` (an e2e run's, from a `-cover` binary) into the coverage; repeatable |
| `--mutation[=changed\|all]` | not run here: mutation testing is `dev-tools/mutation/mutation.sh <project-dir>` (`dev-tools/mutation/README.md`); exits 2 |

It exits 0 when every measure passes, 1 on a regression or an unrecorded
package, and 2 on a usage
error or a measure that couldn't be taken. A failing test suite fails it
too (1), showing the failed tests' output: measures of a broken suite mean
nothing.

By default it runs the suite once:
`go test -race -count=1 -coverprofile=... -coverpkg=<the module's packages> -json ./...`.
`-coverpkg` covers every package from every package's tests, so a package
without tests of its own still counts, at what other tests reach. The one
run feeds both coverage and test time; `-count=1` because a cached result
replays in milliseconds (it is left out when test time isn't selected).

## Who records an improvement

Not the pull request. A check that finds one prints it and says to leave
`quality_baseline/` as it is: when every pull request tightened the
baselines, those that touched different code still conflicted there, and
lost their place while main moved.

The [quality-prune workflow](../../.github/workflows/quality_prune.yml)
runs weekly on main (and by hand: `gh workflow run quality_prune.yml`). It
runs each project's `--prune` on GitHub's runners over at least three runs
(more where `coverage_runs` asks), so coverage counts only what every run
covers, not one lucky run. It uploads the baselines as artifacts and keeps
one issue, "Weekly quality prune: improvements to record", holding the
diff and the commands that make it a pull request
(`dev-tools/ci/quality_prune.sh apply` copies them in). The issue closes when
main has those numbers, and nothing is said when there is nothing to record.
`apply` refuses when main has changed one of those baselines since the run:
run the workflow again then.

What a pull request still changes in `quality_baseline/`:

- **A package that is new, moved or gone.** A check fails on one the
  baseline doesn't record, and `--sync` records just that: a new package
  (at the floor) at its value, a gone one dropped. Nothing else moves.
- **A deliberate regression**, with `--rebaseline --only=<measure>`,
  alone and saying why in its commit.
- **A new project's first baseline.**

When the weekly pull request conflicts with yours, take main's version of
the baseline and run `quality.sh`: an improvement doesn't fail it.

## The measures and their rules

| Measure | Baseline | Regresses when | Notes |
| --- | --- | --- | --- |
| coverage | `coverage.txt`: `<package> <percent>` lines, sorted, then `total <percent>` | a package or the total falls more than 0.3 points below its baseline; a package not in the baseline is under 80% | statement coverage, generated files (a `// Code generated ... DO NOT EDIT.` header) excluded |
| complexity | `complexity.json` | the count of functions over the threshold rises. The mean (by more than 0.1), p90 and max only warn: in a growing module nearly every new function moves them, and the per-function limit is lint's gate | non-test, non-generated functions; thresholds cyclomatic 15, cognitive 20, as lint's |
| testtime | `testtime.json` | never: report-only | warns when the wall time is over 50% (and over 1s) above the baseline |

**Coverage.** Packages are named relative to the module (`.`,
`./internal/x`). The 0.3-point tolerance absorbs rounding (percentages are
kept to one decimal) and the branches that only some runs reach (see
[below](#coverage-that-timing-moves)); it can't accumulate, since the baseline never moves
down. A new package must reach **80%** to land (and the total must still hold, so
a large package at 85% can fail a module whose total is 93%), and is
recorded in the same pull request: a check fails until `--sync` adds it to
the baseline at its own value. A package that is gone (no source left) is a
stale entry: a check fails on it, and `--sync` (or `--prune`) removes it. A package that still has source but is in
no profile, as with a `--coverprofile` of some packages' tests, regresses:
the measurement is partial, and `--prune` keeps its entry and the total. Profiles merge by "covered or not", so a `set`-mode
e2e profile and an `atomic` one from `-race` combine. A `GOCOVERDIR` is
converted with `go tool covdata textfmt`.

**Complexity.** Cyclomatic is gocyclo's, cognitive gocognit's (with
recursion), both used as libraries. A function lint excuses with
`gocognit:ignore` still counts here: lint's suppression is about one
function, this is about the whole. The means are kept to two decimals.
The function count and the ten longest functions (by lines) are recorded
in the baseline for the diff to show, but not gated: a module may grow.
Directories named `testdata` or `vendor`, starting `.` or `_`, and nested
modules (which measure themselves) are skipped.

Only the over-threshold counts are gated: a rise fails, and is fixed
rather than rebaselined (it is a function lint also flags). The mean (past
0.1), p90 and max only warn, because in a growing module nearly every new
function moves them. `--prune` accepts their current values, so a pruned
baseline stops repeating warnings it has seen; nothing about them needs a
rebaseline.

**Test time.** The wall time is from the first `go test -json` event to the
last (packages run in parallel, so their times don't add), and the ten
slowest top-level tests are listed (a subtest's time is in its parent's).
Timing is noisy, and the repo's tests may not depend on it, so it never
fails. `--prune` leaves it alone, so one fast run doesn't become the bar;
only `--rebaseline` moves it.

**Missing baselines.** A check or prune of coverage or complexity without a
baseline is an error (2): create it with `--rebaseline`. Test time without
one is a note.

### Coverage that timing moves

`-coverpkg` credits a package with whatever any test reaches, and an e2e
test with real processes reaches some branches only by timing: a retry, a
back-off, an error path its teardown happens to hit when a context is
cancelled mid-call. Such a block is covered in some runs and not others, and
in a small package one statement is more than the tolerance.

The cure is a test that covers the branch on every run: the gate then
doesn't depend on the timing. What is left is a tail of blocks e2e tests
reach only now and then, rarely the same ones twice (which error branch a
teardown hits). Such a block can't fail a check against a baseline that
never counted it; it fails one only once a lucky run has written it into
the baseline. So a project whose coverage timing moves writes
`quality_baseline/coverage_runs`, a number of runs (after any `#` comment
lines saying why), and its `--sync`, `--prune` and `--rebaseline` run the suite that
many times, each with `-count=1` (a cached result would replay the first
run), and count a block as covered only if every run covers it. A check
stays one run, with the same tolerance: a run that misses only what timing
gives still meets a baseline that never counted it, and one that loses what
every run covered fails as before. The baseline drops only by what the runs
show is noise.

A check's single run usually beats such a baseline a little, so it prints
an improvement; a prune from the reruns then moves only what all of them
cover. `--runs=N` does the same for one invocation, in any mode
(`--report --runs=5` shows the stable coverage). Without the file, every
mode runs the suite once, as before. Runs only matter to coverage, so
without it (`--only=testtime`) the suite runs once. A `--coverprofile`
stands in for the suite's runs: it is measured as given, so `coverage_runs`
doesn't apply to it, and `--runs` with it is refused.

To find the blocks that flip, run the measure a few times with
`-coverprofile` and compare which blocks each run covers; cover the ones
most runs reach with tests first, since they are the ones a check misses.

## A new project

Copy `slop-bot/quality.sh`, run `<project>/quality.sh --rebaseline`, and
commit `<project>/quality_baseline/`. In a project's first baseline every
package is accepted as it stands (a rebaseline has no floor); from then on
a new package needs 80%. Add a CI step running it after `test.sh`.

`spec/every_project_spec.sh` checks that every project in
`dev-tools/lint/projects.txt` has an executable `quality.sh` built on
`quality_lib.sh`, unless `pending.txt` lists it. `pending.txt` held every
project when this landed, and only shrinks: a project that gets a
`quality.sh` leaves it, and a Go project the branch adds to it (against the
merge-base with `main`, or `QUALITY_BASE`) fails. `quality_lib.sh` measures
only Go so far, so a new TypeScript or Python project goes in `pending.txt`
until it gains a `quality_<language>`. CI fetches `main` for that and sets
`QUALITY_REQUIRE_BASE=1`, so the check can't silently skip there.

## Tools

| Tool | Version | License | Used for |
| --- | --- | --- | --- |
| golang.org/x/tools/cover | x/tools 0.53.0 | BSD-3-Clause | reading cover profiles |
| `go tool covdata` | the Go toolchain's | BSD-3-Clause | converting a `GOCOVERDIR` |
| gocyclo | 0.6.0 | BSD-3-Clause | cyclomatic complexity, as a library |
| gocognit | 1.3.0 | MIT | cognitive complexity, as a library (lint runs the same version's CLI) |
| golang.org/x/mod | 0.43.0 | BSD-3-Clause | reading `go.mod`'s module path |
| golang.org/x/tools/go/{packages,ssa,callgraph/rta} | x/tools 0.53.0 | BSD-3-Clause | `cmd/testsupport`'s call graphs |
| testify | 1.12.1 | MIT | the Go tests |
| shellspec | 0.28.1 | MIT | the shell tests (`spec/`) |

The Go dependencies are pinned in `go.mod` here; `quality_lib.sh` builds the
CLI with `GOWORK=off`, against this module's own `go.sum`, as lint builds its
tools. shellspec is installed from its release tarball
(`shellspec-dist.tar.gz`, unpacked with `shellspec` on `PATH`); CI's
`.github/actions/setup` does the same, checking its sha256.

This module also holds `cmd/testsupport`, which lint's deadcode check
runs: it lists the test support deadcode reports (what no main reaches but
another package's tests do), for `dev-tools/lint/go.sh` to drop
(`dev-tools/lint/README.md`). `go.sh` builds it with its own tools.

## Tests

`dev-tools/quality/test.sh`: lint, `gofmt`, `go vet`, `go test -race`, then
`shellspec` (from this directory). The Go tests cover the CLI end to end on
scratch modules and each measure's parsing and rules; one builds a real
`-cover` binary to read its `GOCOVERDIR`. The specs cover `quality_lib.sh`'s
flags and its runs with `go` and the CLI stubbed, and the every-project
check against the real repo.
