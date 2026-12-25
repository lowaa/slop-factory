# Contributing

Use a branch off `main` and open a pull request. Follow the
[review procedure](CLAUDE.md#self-review) and include the verdict and
disposition of findings in the PR description.

## Set up a checkout

Use the Go version in [go.work](go.work), Node.js 22, Bash 5 or later,
Git, jq and Docker. Install [ShellSpec](https://github.com/shellspec/shellspec)
0.28.1 on `PATH` and uv for the Ruff tests. See the
[slop-bot development guide](slop-bot/docs/dev_setup.md) for tmux and
other harness prerequisites.

From the repository root, install all npm workspaces and the browser used
by the host-side CSS tests.

```sh
npm ci
npx playwright install chromium
```

On Apple silicon, install Bash with `brew install bash` and put it before
`/bin/bash` on `PATH`. Keep host scripts compatible with BSD and GNU tools.
CI runs the host suites on Linux, and on macOS [after the merge](#macos-jobs);
Docker suites run on Linux only.

## Check a change

Run `dev-tools/lint/lint.sh --changed` first, then each affected project's
`test.sh`, `scan.sh` and `quality.sh` where present. See the guides for
[lint](dev-tools/lint/README.md), [security scans](dev-tools/security/README.md)
and [quality baselines](dev-tools/quality/README.md).

| Suite | Commands |
| --- | --- |
| slop-bot | `slop-bot/test.sh` |
| slop-tickets | `slop-tickets/test.sh` |
| slop-voice | `slop-voice/test.sh` and `slop-voice/e2e/test.sh` |
| Harness | `harness/test.sh` |
| Ticketing | `ticketing/test.sh` |
| Review and reporting | `slop-review/test.sh` and `slop-review/report/test.sh` |
| Shared frontend packages | `js-components/test.sh unit` and `js-components/test.sh storybook` |
| CI and lint tooling | `dev-tools/ci/test.sh`, `dev-tools/lint/spec.sh` and `bats/run.sh --recursive dev-tools` |
| Shared-machine tooling | `dev-tools/gate/test.sh` |
| Quality and mutation tooling | `dev-tools/quality/test.sh` and `dev-tools/mutation/test.sh` |

`dev-tools/ci/affected.sh` lists the projects affected by committed changes
on your branch, including dependants. Shared changes such as `go.work`,
the root npm manifests, `.github/` or `dev-tools/` select every project.
A pull request's CI run and each push to `main` run the affected projects'
jobs; a nightly run tests everything and keeps an issue open while it fails.
The [CI workflow](.github/workflows/ci.yml) always runs repo-wide lint
and checks the shared fixtures. `ci-ok` summarizes the required jobs.

[Mutation testing](dev-tools/mutation/README.md) runs weekly and on demand.

### Quality baselines

A pull request leaves an improvement out of `quality_baseline/`: the
[weekly quality-prune run](dev-tools/quality/README.md#who-records-an-improvement)
records improvements on main, in one pull request, so pull requests that
touch different code don't conflict there. A pull request still changes
the baseline for a package it adds, moves or removes (`quality.sh --sync`,
which a check asks for) and for a deliberate regression
(`--rebaseline --only=<measure>`, saying why). A regression fails as ever.

### Database migrations

`state.db` (`slop-bot/internal/state/migrations/`) and `tickets.db`
(`ticketing/local/migrations/`) take goose migrations numbered in order,
and each directory's `LATEST` names the last one. Two pull requests that
each add the next number would otherwise both pass and break main together.
So take the next free number **just before merging**, not when you start:
fetch `main`, renumber yours past its last if it moved, and update
`LATEST`. CI's first job runs `dev-tools/ci/migrations.sh`, which fails
with a plain message when two migrations share a number, one is left
out, or `LATEST` isn't the last. Run it yourself after renumbering.

A migration that copies rows or renames a table can lose a user's data
without failing. Give migration N a test that opens a database at
`migrationsUpTo(t, N-1)`, puts rows in every table it moves, upgrades it and
finds them all. `migrations.sh` fails without the call; check yourself that
adding `WHERE 0` to each copy fails the test.

### macOS jobs

GitHub is short of macOS machines, so the macOS jobs have
[their own workflow](.github/workflows/macos.yml) and never hold up a merge.
They run on `main` after it, and by hand (`gh workflow run macos.yml --ref
<branch>`). For work that is about macOS, label the pull request `macos`: it
then runs the macOS jobs for what it tests or uses, now and on each push.

On `main`:

- The [macos-retry workflow](.github/workflows/macos_retry.yml) reruns a job
  GitHub found no machine for, and opens an issue when one has waited for days.
- The [macos-report workflow](.github/workflows/macos_report.yml) opens an
  issue for each job that failed, naming the merge it first failed on, and
  closes it when the job passes. slop-bot is used on Macs, so fix one ahead of
  other slop-bot work.
- The tag `slop-bot-macos-ok` is the last commit slop-bot's macOS jobs all
  passed on.

## Refresh shared fixtures

The router and privacy tests read [copies](testdata/go-server-kit/) of the
redirect cases and four legal tables from the workspace's selected
`github.com/lowaa/go-server-kit` version. While privacy is parked
([js-components/parked.txt](js-components/parked.txt)), its legal tables
aren't compared and may lag the kit; `--update` refreshes them anyway. After
upgrading the kit, run

```sh
dev-tools/ci/kit_fixtures.sh --update
dev-tools/ci/kit_fixtures.sh
js-components/test.sh unit
```

If a legal table changed, copy its text into the corresponding constant in
[legal_table_fixtures.ts](js-components/privacy/src/legal_docs/legal_table_fixtures.ts),
preserving the trailing newline and escaping backslashes. Rerun the unit
suite (while privacy is parked, also `npm test -w js-components/privacy`) and commit the updated copies and constants together.
