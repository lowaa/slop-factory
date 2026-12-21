# Mutation testing

Coverage says which lines the tests ran; mutation testing says whether they
would notice if those lines were wrong. The tool changes the code one way at
a time (`<` to `<=`, `+` to `-`, `==` to `!=`), runs the package's tests,
and counts the mutant **killed** when a test fails, **survived** (lived)
when they all pass. A survivor is a line the tests execute but don't check.

It is slow, because the tests run once per mutant, so it runs weekly and on
demand (`.github/workflows/mutation.yml`), never on a pull request. A
scheduled run on `main` that fails opens an issue, "The weekly mutation run
is failing" (or comments on the one open), and the next green run closes it
(`dev-tools/ci/mutation_issue.sh`).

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
| `--packages=P[,P]` | package patterns relative to the project (`./internal/state`, `./internal/agents/...`), instead of the project's list |

It exits 0 when every score passes, 1 on a regression, and 2 on a usage
error or a run that couldn't be taken (a pattern that matches no package, a
failing test suite, gremlins failing or timing out). A package that can't
be measured doesn't stop the others: they are still run and scored, and the
run exits 2 at the end, naming what wasn't measured. One slow package once
hid every other package's score for a month.

## What it reports

For each package: mutants killed, survived, timed out, not covered, and the
**score**: `(killed + timed out) / (killed + survived + timed out)`. A mutant
that makes the tests hang counts as caught, as in PIT and Stryker. Mutants
in code no test covers ("not covered") are left out of the score: they say
nothing about the tests' strength, and `quality.sh`'s coverage already gates
them. Gremlins counts a mutant that fails to compile (such as changing
a `+` to a `-` on strings) as killed because `go test` exits with code 1.
This can inflate the score. The total is reported but not ratcheted.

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
`internal/tickets`, `internal/tickets/local`, `internal/state` and
`internal/agents`. Add a package to the list and `--rebaseline
--packages=<it>` to start ratcheting it. A package whose tests need
Docker, a network or a long-running daemon makes a poor candidate: each
mutant reruns them.

## Keeping a run bounded

- Gremlins times each mutant's test run out at `MUTATION_TIMEOUT_COEFFICIENT`
  (default **10**) times the package's own test time, so a mutant that makes
  a loop infinite costs seconds. Its default is 3, which on a busy machine
  times out mutants whose tests pass in time: a timeout counts as caught, so
  that inflates the score.
- The package's own test time is `mutation.sh`'s coverage run of that package
  alone (`go test -coverpkg <pkg> <pkg>`), handed to gremlins as
  `--coverage-profile` and `--coverage-elapsed`. Gremlins' own coverage run
  takes in the subpackages' tests too, so `slop-bot`'s `internal/agents` got
  each mutant's timeout from `agentfsm`'s minute-long exploration: ten
  minutes for a suite that takes five seconds.
- A mutant that breaks a step usually leaves a test waiting out its safety
  net, and `-failfast` stops no test already started, which in a suite of
  parallel tests is all of them. A project can make its tests fail fast
  under a switch in `mutation_baseline/env`: `slop-bot`'s
  `SLOP_BOT_MUTATION=1` shortens `internal/agents`' step timeout and ends
  the test binary at the first failure.
- One package may take `MUTATION_PACKAGE_TIMEOUT` seconds (default **7200**)
  in all; past that the run says how many mutants it decided and the package
  counts as not measured (2), not a quiet partial result. Gremlins gets 30s
  after the cap's SIGTERM, as it waits for the mutants in flight, then
  SIGKILL. Needs `timeout(1)` (GNU coreutils; `gtimeout` on a Mac with
  coreutils), else the cap is not enforced and the run says so. The CI job's
  own limit is `timeout-minutes` in `mutation.yml` (240).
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
- `MUTATION_WORKERS` mutants are tested at once (default `min(4, cores)`):
  each worker copies the module and runs its tests, and contention
  turns into spurious timeouts.
- Each package is its own gremlins run, with `--coverpkg` limited to it,
  and its coverage is its own tests' alone (`mutation.sh`'s coverage run),
  as each mutant is then tested against the package's own tests only. A
  line that only another package's tests reach is "not covered", not a
  survivor no test here could kill.
- It runs with `GOWORK=off` and `GOFLAGS=-count=1`. Gremlins tests its
  mutants in a copy of the module that has no `go.work`, and counts a failed
  build as killed, so a project that needs the workspace to build would
  score 100% for nothing; without it the run fails at once instead. And a
  cached coverage run replays in milliseconds, which sets every mutant's
  timeout so short that the survivors time out and count as caught.
- `mutation.sh` only scores packages whose directory matches their package
  name. It refuses a mismatched package (such as `package main` in `cmd/x`)
  when named explicitly and skips it with a warning in a `...` pattern.

## Choice of tool

Pinned in `go.mod` as a `tool` directive, built with `GOWORK=off` against
this module's own `go.sum`, as `dev-tools/quality` builds its CLI:

| Tool | Version | License | Why |
| --- | --- | --- | --- |
| [gremlins](https://github.com/go-gremlins/gremlins) | 0.7.0 | Apache-2.0 | chosen: JSON result per mutant (type, line, column, status), coverage-guided (only mutants a test reaches are run), a per-mutant timeout coefficient, a worker count, builds and runs on Go 1.27 |
| [avito-tech/go-mutesting](https://github.com/avito-tech/go-mutesting) | untagged (pseudo-version) | MIT | maintained, but no tagged releases to pin, text-only output to scrape, and no coverage guidance: it runs every mutant against its package's tests, covered or not |

Gremlins enables conditional boundary and negation, arithmetic, increment,
decrement and sign inversion by default. The integration lives in
`mutation.sh` and `internal/gremlins`, which reads its JSON output.

Limits to know: it tests each mutant in a copy of the module, so a project
must build from its own directory with `GOWORK=off` (a dependency resolved
only by the root `go.work` fails the run); and it walks the directory it is given, subdirectories too, so
`mutation.sh` keeps only the files directly in each package, which each
subdirectory's own run covers. Tests that live in another package (a shared
conformance suite, as `ticketing/conformance`, which `slop-bot`'s
`internal/tickets/local` runs) don't kill the mutants of the package they
exercise. A suite the package's own tests call (local's) counts; one only
another package runs leaves those lines "not covered", and the package's
score says only what its own tests check. Coverage, which `quality.sh`
gates, still counts them.

## Tests

Install shellspec as `dev-tools/quality/README.md` says. `dev-tools/mutation/test.sh`: lint, `gofmt`, `go vet`, `go test -race`, then
`shellspec`. The Go tests cover the report parsing, the score rules and the
CLI's modes end to end on scratch projects. The specs cover `mutation.sh`'s
arguments, package expansion, and its runs with `go`, gremlins and the CLI
stubbed, including a gremlins that leaves an orphan behind and a run
terminated mid-way. CI runs it, and the project's own `quality.sh`, as the
`dev-tools-mutation` job.
