# Mutation testing

Coverage says which lines the tests ran; mutation testing says whether they
would notice if those lines were wrong. The tool changes the code one way at
a time (`<` to `<=`, `==` to `!=`, `&&` to `||`), runs the package's tests,
and counts the mutant **killed** when a test fails, **survived** (lived)
when they all pass. A survivor is a line the tests execute but don't check.

It is slow, because the tests run once per mutant, so it runs weekly and on
demand (`.github/workflows/mutation.yml`), never on a pull request. A
scheduled run on `main` that fails opens an issue, "The weekly mutation run
is failing" (or comments on the one open), and the next green run closes it
(`dev-tools/ci/mutation_issue.sh`). A run started by hand on `main` counts too,
unless it was given a project or packages.

```sh
dev-tools/mutation/mutation.sh slop-bot                    # check the default packages
dev-tools/mutation/mutation.sh slop-bot --packages=./internal/state
dev-tools/mutation/mutation.sh slop-bot --report           # reports to mutation-reports/slop-bot/
dev-tools/mutation/mutation.sh slop-bot --prune            # after an improvement
dev-tools/mutation/mutation.sh slop-bot --rebaseline       # deliberate: say why in the commit
```

| Flag | |
| --- | --- |
| `<project-dir>` | a Go module (a directory with a `go.mod`); required |
| (none) | check: fail when a package's score is more than 2 points below its baseline, or a new package is under 80% |
| `--prune` | tighten the baseline where a score improved, add new packages at or over 80%, drop packages whose source is gone; never loosens, and still fails on a regression |
| `--rebaseline` | record the current scores of the packages run, whatever they are; entries for packages not run stay. Deliberate: its commit says why |
| `--report` | write the reports to `${MUTATION_REPORT_DIR:-<repo>/mutation-reports}/<project>/` and print the comparison; never fails |
| `--plan` | print what there is to measure as a JSON array of `{project, package, share}`, CI's job matrix |
| `--measure=I/N` | measure share I of N of the one package `--packages` names, into `MUTATION_REPORT_DIR`; compares nothing |
| `--from=DIR` | take the results from the shares measured into `DIR` (a project's directory in a report) instead of running any mutant, then check, `--prune`, `--rebaseline` or `--report` as usual |
| `--packages=P[,P]` | package patterns relative to the project (`./internal/state`, `./internal/agents/...`), instead of the project's list |

It exits 0 when every score passes, 1 on a regression, and 2 on a usage
error or a run that couldn't be taken (a pattern that matches no package, a
failing test suite, gremlins failing or timing out). A package that can't
be measured doesn't stop the others: they are still run and scored, and the
run exits 2 at the end, naming what wasn't measured. One slow package once
hid every other package's score for a month.

## The weekly run, in shares

One machine can't measure `slop-bot` in the time a job may take, so the
workflow does it in three steps:

1. `plan` lists the shares: one per package, or as many as
   `mutation_baseline/shares.txt` gives it.
2. `measure` runs a job per share. A package in N shares has its files dealt
   out between them, evenly by their number of operators; each share still runs
   the package's whole coverage and test map, so a mutant is judged by the same
   tests as in an unsplit run.
3. `score` puts them together and compares each package's score with the
   baseline. A share that is missing (cut off, failed, never run) fails it,
   named, and its package gets no score.

What a share costs is mostly building: `internal/agents` and its tests take
7 to 9 CPU-seconds to compile for each mutant, more than its tests run for. So
when a share nears an hour, raise the package's count in `shares.txt`: the
two-hour cap (`MUTATION_PACKAGE_TIMEOUT`) is on each share.

A run's `mutation-report-*` artifact is enough to lock an improvement in
without a run, from the same commit:
`mutation.sh slop-bot --prune --from=<artifact>/slop-bot`. A local run without
these flags measures every package whole.

## What it reports

For each package: mutants killed, survived, timed out, over memory, not
covered, not viable, errored and skipped, and the **score**:
`(killed + timed out + over memory) / (those + survived)`. A mutant that makes
the tests hang counts as caught, as in PIT and Stryker; gremlins' `TIMED OUT`
(the build included) and `RUN TIMED OUT` (the test binary alone) are one
count here. **Over memory** is a mutant whose run went past
`MUTATION_TEST_MEMORY`, caught for the same reason (gremlins reports it as
`ERRORED`, with the reason `memory_limit`). If a package suddenly has many of
those, its tests or its build need more than the limit without any mutant:
raise it. The rest are left out of the score, as no test ruled on them:

- **not covered**: no test of the package reaches the code. `quality.sh`'s
  coverage already gates it.
- **not viable**: the mutant doesn't compile (a `+` between strings made `-`).
- **errored**: the tests were killed or didn't start. That points to memory,
  disk or workers, not to the tests (but see over memory); many of them make a score rest on few
  mutants.
- **skipped**: a `//nomutant` directive in the source.

A report with another schema version, or a status not listed here, is an error
(2), so a gremlins upgrade can't leave mutants uncounted. The total is reported
but not ratcheted.

`--report` (or setting `MUTATION_REPORT_DIR`, as CI does) also writes, per
project: `summary.txt`, `survivors.txt` (every survivor as
`path/file.go:line:column MUTATION_TYPE`, which opens in an editor),
each package's raw gremlins JSON under `gremlins/`, and each package's log
under `logs/`, a failed one's too. The survivors are the
output to read: each one names a line and the change the tests didn't
notice.

## The baseline

Per project, in `<project>/mutation_baseline/`:

| File | |
| --- | --- |
| `score.txt` | `<package> <percent>` lines, sorted; written by `--prune` and `--rebaseline` |
| `packages.txt` | the packages a run covers by default, one pattern a line, `#` comments |
| `shares.txt` | optional: `<package> <count>` lines, `#` comments: how many jobs the weekly run splits a package between |
| `env` | optional: `KEY=VALUE` lines, `#` comments, exported for every run (local, CI and the suggested `--prune`), for a test switch a score rests on |

Rules, as `quality.sh`'s coverage: a score may not fall more than the
tolerance (**2 points**, since a package has tens of mutants and one flaky
timeout or one new survivor moves its score a point or two) below its
baseline; a new package must reach the **80%** floor; the baseline only
tightens (`--prune`), and `--rebaseline` is a deliberate loosening. A
baseline package that wasn't run is left alone, so a `--packages` run of a
subset is fine. A package with no covered mutants has no score and isn't
ratcheted.

### Which packages

All of a module takes hours, so `packages.txt` names a core subset whose
tests are fast and whose logic is worth protecting. For `slop-bot`:
`internal/state`, `internal/agents`, and the packages that decide who may
do what (`internal/control`, `internal/mergeguard`, `internal/retention`);
for `ticketing`, `local`. Add a package to the list and `--rebaseline
--packages=<it>` to start ratcheting it. A package whose tests need
Docker, a network or a long-running daemon makes a poor candidate: each
mutant reruns them.

## Keeping a run bounded

- Gremlins times each mutant's test run out at `MUTATION_TIMEOUT_COEFFICIENT`
  (default **10**) times the package's own test time, and never under a minute
  (`--timeout-min`), so a mutant that makes a loop infinite costs a minute or
  so. Its default is 5, which on a busy machine times out mutants whose tests
  pass in time: a timeout counts as caught, so that inflates the score. The
  build isn't counted: gremlins allows two more minutes for it.
- A mutant's build and tests may take `MUTATION_TEST_MEMORY` (default **2G**;
  `0` for no limit) between them. Gremlins measures them a few times a second
  and ends a run that is over (`--test-memory-limit`). A mutant that made a
  loop allocate without end once took 49 GB, and the machine with it. A project
  whose tests need more sets it in `mutation_baseline/env`. Under `gate` the
  whole run has a limit too, which would end it with every mutant's result.
- The coverage run is `mutation.sh`'s own, of that package alone
  (`go test -coverpkg <pkg> <pkg>`), handed to gremlins as `--coverage-profile`,
  with the test time from its `ok` line as `--coverage-elapsed`. Gremlins' own
  coverage run takes in the subpackages' tests too, while each mutant is tested
  against the package's own: a line only a subpackage's tests reach would count
  as covered, and its mutants as survivors.
- Each mutant runs only the tests that execute its line (`--test-selection`),
  or the whole suite when gremlins can't tell which do. It first runs every
  test alone to find out, afresh each run, and adds what it learns to the
  coverage; it gets no `--coverpkg`, or a subpackage's tests would count too. On `slop-bot` this took a v0.9.2 run
  from 2h53m to 1h59m, and cost no kill we could reproduce.
- A mutant that breaks a step usually leaves a test waiting out its safety
  net, and `-failfast` stops no test already started, which in a suite of
  parallel tests is all of them. A project can make its tests fail fast
  under a switch in `mutation_baseline/env`: `slop-bot`'s
  `SLOP_BOT_MUTATION=1` shortens its tests' limit on each wait, ends
  `internal/agents`' test binary at the first failure, and has `agentfsm`
  skip its exhaustive exploration when a quicker test already fails.
- One package may take `MUTATION_PACKAGE_TIMEOUT` seconds (default **7200**) in
  all; past that the run says how many mutants it decided and the package
  counts as not measured (2), not a quiet partial result. Gremlins gets 30s
  after the cap's SIGTERM to stop the mutants in flight, then SIGKILL. Needs
  `timeout(1)` (GNU coreutils; `gtimeout` on a Mac with coreutils), else the
  cap is not enforced and the run says so. The CI jobs' own limit is
  `timeout-minutes` in `mutation.yml` (150), past the cap.
- The coverage run and gremlins run in a session of their own, and whatever
  is left in it when they finish (or `mutation.sh` is killed or interrupted)
  is killed: a killed gremlins otherwise left its test binaries running.
  Nothing they start inherits a file descriptor past stderr, so even a
  process that escapes the session (a daemonised tmux server) can't hold a
  caller's lock (`flock LOCK mutation.sh`). `TMPDIR` points into the run's
  scratch directory, removed on exit, so a killed test's temporary
  directories go with it. Needs `setsid(1)`, `ps` and `pkill` (util-linux,
  procps); without `setsid` the run goes ahead without the cleanup, and says
  so. After go-quality's `mutation.sh` (its #7).
- `MUTATION_WORKERS` mutants are tested at once, and as many tests are run at once
  to find their lines (default `min(4, cores)`): each worker builds and runs
  the package's tests, and contention turns into spurious timeouts.
- Each package is its own gremlins run, with `--coverpkg` limited to it,
  and its coverage is its own tests' alone (`mutation.sh`'s coverage run),
  as each mutant is then tested against the package's own tests only. A
  line that only another package's tests reach is "not covered", not a
  survivor no test here could kill.
- It runs with `GOWORK=off` and `GOFLAGS=-count=1`: the module is measured as
  it builds alone, from its own `go.mod`, and a cached coverage run has no test
  time to scale the timeouts from.
- `mutation.sh` only scores packages whose directory matches their package
  name. It refuses a mismatched package (such as `package main` in `cmd/x`)
  when named explicitly and skips it with a warning in a `...` pattern.

## Choice of tool

Pinned in `go.mod` as a `tool` directive, built with `GOWORK=off` against
this module's own `go.sum`, as `dev-tools/quality` builds its CLI:

| Tool | Version | License | Why |
| --- | --- | --- | --- |
| [gremlins](https://github.com/go-gremlins/gremlins) | 0.9.2 | Apache-2.0 | chosen: versioned JSON result per mutant (type, line, column, status), coverage-guided (only mutants a test reaches are run), a per-mutant timeout coefficient, a worker count, builds and runs on Go 1.27 |
| [avito-tech/go-mutesting](https://github.com/avito-tech/go-mutesting) | untagged (pseudo-version) | MIT | maintained, but no tagged releases to pin, text-only output to scrape, and no coverage guidance: it runs every mutant against its package's tests, covered or not |

`mutation.sh` names every mutator (`MUTATION_MUTATORS`), so an upgrade that
changes gremlins' defaults can't move the baselines. The nine gremlins v0.9.2
runs by default are on: conditional boundary and negation, arithmetic,
increment and decrement, sign inversion, logical operators (`&&` to `||`),
and the compound assignments' three (`+=` to `-=`, `|=` to `&=`, and `+=` to
`=`). Bitwise operators and loop control (`break` to `continue`) are off. A
spec fails when gremlins gains one the list doesn't name. Turning one on
changes every score, so it is a change of its own. The integration lives
in `mutation.sh` and `internal/gremlins`, which reads its JSON output.

Limits to know: a project must build from its own directory with `GOWORK=off`
(a dependency resolved only by the root `go.work` fails the run); it lays each
mutant over the source at build time, so a test that reads its package's `.go`
files sees the original; its tests run in the module itself, several at once,
so they mustn't write there; and it walks the directory it is given,
subdirectories too, so `mutation.sh` excludes them (`--exclude-files /`): each
subdirectory's own run covers it. Tests that live in another
package (a shared conformance suite, as `ticketing/conformance`, which
`ticketing/local` runs) don't kill the mutants of the
package they exercise. A suite the package's own tests call (local's) counts;
one only another package runs leaves those lines "not covered", and the
package's score says only what its own tests check. Coverage, which
`quality.sh` gates, still counts them.

## Tests

Install shellspec as `dev-tools/quality/README.md` says. `dev-tools/mutation/test.sh`: lint, `gofmt`, `go vet`, `go test -race`, then
`shellspec`. The Go tests cover the report parsing, the score rules and the
CLI's modes end to end on scratch projects. The specs cover `mutation.sh`'s
arguments, package expansion, and its runs with `go`, gremlins and the CLI
stubbed, including a gremlins that leaves an orphan behind and a run
terminated mid-way. CI runs it, and the project's own `quality.sh`, as the
`dev-tools-mutation` job.
