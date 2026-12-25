# slop-review

LLM code review of a change. Agents run it on their own work before calling
it done (see the Self-review section of the repo's `CLAUDE.md`), and it works
on any git repository, not just this one. A review is one fresh session
that sees only what the change is meant to do, the diff and the
repository, never the author's reasoning.

| Directory | What it is |
|---|---|
| this directory | `review.sh` and the `slop-review` binary, the persona prompts (`personas/`), the orchestrator that splits large changes, and the benchmark (`bench.sh`). |
| [`report/`](report) | The run-report contract: wire types, validation and the HTTP client that posts a run. Only used when reporting to a server. |

```
slop-review/review.sh --intent /tmp/intent.md > /tmp/review.json
```

Output is one JSON object: `.review.verdict`, `.review.findings[]` and
`.markdown`. `review.sh --help` has every option.

## One pass

The defaults are a single large-context pass: the `standard` persona over
the whole change in one session (`--chunk-diff-bytes` and
`--max-diff-bytes` 1000000, `--context-budget-bytes` 2000000), with
`--max-turns=40` and reasoning effort `xhigh` where the provider takes one,
on `codex` (`gpt-5.6-luna`). Only a change over a megabyte is split, with a
pass over the seams between its parts. `--overview` (or
`SLOP_REVIEW_OVERVIEW=true`) adds a blast-radius session first, mapping what
outside the diff depends on what it changed; it is off by default because
the `codex` and `claude` reviewers explore the repository with their own
tools, dependents of the diff included. The other personas (`security`,
`concurrency`, `test-efficacy`, or `--persona=all`) are there to choose
explicitly; nothing requires them.

| Provider | Effort it is sent by default |
|---|---|
| `claude` | `xhigh`, as `claude -p --effort xhigh` |
| `codex` | `xhigh`, as `-c model_reasoning_effort="xhigh"` |
| `chatgpt` | `xhigh`, as the Responses API's `reasoning.effort` |
| `openrouter`, `openai` | none: they take no effort parameter, so the model's default applies (on OpenRouter, a `-pro` slug selects more) |

A chosen effort (`--reasoning-effort`, `SLOP_REVIEW_REASONING_EFFORT`, or the
central config) beats the default, and is still refused where the provider
can't take it. An empty effort in the central config gets the default.

## Providers

| `--provider` / `SLOP_REVIEW_PROVIDER` | Model (default) | Needs |
|---|---|---|
| `codex` (default) | `gpt-5.6-luna` | `codex` on PATH, logged in. Local machines only. |
| `claude` | `claude-sonnet-5-5` | `claude` on PATH, logged in, and Claude Code's sandbox (bubblewrap and socat on Linux). Local machines only. |
| `openrouter` | `openai/gpt-5.6-luna` | `OPENROUTER_API_KEY` |
| `openai` | `gpt-5.6-luna` | `OPENAI_API_KEY` |
| `chatgpt` | `gpt-5.6-luna` | `pi` 0.99.1+, logged in with Sign in with ChatGPT. Local machines only. |

`claude` and `codex` hand each session to the vendor's CLI, held read-only
and offline by its own sandbox; if the sandbox can't start, the run is
refused, never made unsandboxed. Everything slop-review sends a provider is
redacted, and for `claude` it also denies reads of secret-shaped files in
the checkout and of credential stores under `$HOME`, and of the login
directories named by `$CODEX_HOME` and `$PI_CODING_AGENT_DIR` (a supervisor
keeps them outside `$HOME`). Unset or empty variables are skipped, a
relative one is resolved against the working directory, and one that does
not exist is skipped like any other missing path. A run is refused if one of
them is, or contains, the checkout. `$CLAUDE_CONFIG_DIR` is not denied as a
whole, since claude reads its own settings from it; only its
`.credentials.json` is. Because those CLIs open
files themselves and print their own tool output, their reviews carry a
warning that slop-review's secret denylist and tool-output redaction
(including the output cap) apply only to its managed loop: what the CLI
reads is not withheld from it, and its own tool output is not redacted or
truncated.

## Settings and the .env

Engine: **managed loop** is slop-review's own agent loop, used by
`chatgpt`, `openrouter` and `openai`; **CLI** is the vendor CLI driving the
session, used by `codex` and `claude`. A setting marked "managed loop only"
does nothing on a CLI provider, and giving it there adds a warning to
`.review.warnings[]` saying so (the defaults alone do not warn).

| Setting (flag / env) | Engine | What it does |
|---|---|---|
| `--provider` / `SLOP_REVIEW_PROVIDER` | both | Chooses the provider (and so the engine). |
| `--base-url` / `SLOP_REVIEW_BASE_URL` | managed loop | Redirects an OpenAI-compatible endpoint; refused for a CLI provider. |
| `--model` / `SLOP_REVIEW_MODEL` | both | Model the session runs on. |
| `--reasoning-effort` / `SLOP_REVIEW_REASONING_EFFORT` | both | Effort where the provider accepts one. |
| `--persona` / `SLOP_REVIEW_PERSONA` | both | Which persona(s) review the change. |
| `--persona-dir` / `SLOP_REVIEW_PERSONA_DIR` | both | Where persona prompts are loaded from. |
| `--repo-root` / `SLOP_REVIEW_REPO_ROOT` | both | Repository under review. |
| `--from-commit-hash` / `SLOP_REVIEW_FROM_COMMIT_HASH` | both | Reviews forward from this commit instead of the merge-base. |
| `--intent` / `SLOP_REVIEW_INTENT` | both | What the change is meant to do. |
| `--max-turns` / `SLOP_REVIEW_MAX_TURNS` | managed loop only | Tool-call turns per session (default 40); the CLI runs its own loop, so no turn limit is applied. |
| `--tool-output-cap-bytes` / `SLOP_REVIEW_TOOL_OUTPUT_CAP_BYTES` | managed loop only | Truncates a tool's output (default 8000); the CLI's own tool output is neither truncated nor redacted. |
| `--context-budget-bytes` / `SLOP_REVIEW_CONTEXT_BUDGET_BYTES` | managed loop only | Elides old tool results past this conversation size (default 2000000); the CLI does not elide. |
| `--max-diff-bytes` / `SLOP_REVIEW_MAX_DIFF_BYTES` | both | Diff inlined per session (default 1000000). |
| `--chunk-diff-bytes` / `SLOP_REVIEW_CHUNK_DIFF_BYTES` | both | Diff size that splits into parallel parts (default 1000000). |
| `--parallelism` / `SLOP_REVIEW_PARALLELISM` | both | Concurrent sessions (default 4). |
| `--seam-pass` / `SLOP_REVIEW_SEAM_PASS` | both | Cross-part pass over the seams (default true). |
| `--overview` / `SLOP_REVIEW_OVERVIEW` | both | Blast-radius overview session first (default false). |
| `--allow-secrets` / `SLOP_REVIEW_ALLOW_SECRETS` | both | Lets the diff carry secret-shaped files and managed-loop tools stop refusing them; claude's sandbox still denies its own reads, while codex's sandbox cannot. |
| `--run-checks` / `SLOP_REVIEW_RUN_CHECKS` | CLI only | Lets the reviewing CLI build and run tests (default false); the managed loop has no shell tool. |
| `--report-to` / `SLOP_REVIEW_REPORT_URL` | both | Report server URL. |
| `--report-remote` / `SLOP_REVIEW_REPORT_REMOTE` | both | Git remote for the reported branch (default `origin`). |
| `--report-repo` / `SLOP_REVIEW_REPORT_REPO` | both | Reported repository name. |
| `--report-spool-dir` / `SLOP_REVIEW_REPORT_SPOOL_DIR` | both | Where an undelivered report is spooled. |
| `--report-token-command` / `SLOP_REVIEW_REPORT_TOKEN_COMMAND` | both | Command that prints a report token. |
| `--overview-cache-dir` / `SLOP_REVIEW_OVERVIEW_CACHE_DIR` | both | Cache for overview results. |
| `--source-dir` / `SLOP_REVIEW_SOURCE_DIR` | both | Checkout root reported as tool source. |
| `--tool-version` / `SLOP_REVIEW_TOOL_VERSION` | both | Reported slop-review version. |
| `--tool-version-dirty` / `SLOP_REVIEW_TOOL_VERSION_DIRTY` | both | Whether the reported version is dirty. |
| `--bench-case` / `SLOP_REVIEW_BENCH_CASE` | both | Benchmark case to run. |
| `--bench-variant` / `SLOP_REVIEW_BENCH_VARIANT` | both | Benchmark variant to run. |
| `--bench-run` / `SLOP_REVIEW_BENCH_RUN` | both | Benchmark run number. |
| `--provider-config-cache-dir` / `SLOP_REVIEW_PROVIDER_CONFIG_CACHE_DIR` | both | Cache for the central provider config. |
| `--fallback-provider` / `SLOP_REVIEW_FALLBACK_PROVIDER` | both | Fallback provider for chosen failure classes. |
| `--fallback-model` / `SLOP_REVIEW_FALLBACK_MODEL` | both | Fallback model. |
| `--fallback-reasoning-effort` / `SLOP_REVIEW_FALLBACK_REASONING_EFFORT` | both | Fallback reasoning effort. |
| `--fallback-on` / `SLOP_REVIEW_FALLBACK_ON` | both | Failure classes that take the fallback. |

Every `SLOP_REVIEW_*` setting is a flag, an environment variable or a line
in a `.env` file, in that order of precedence: a flag beats the
environment, which beats the `.env` (an empty environment variable counts as
unset), which beats the defaults. `review.sh` reads the `.env` at the root of
its own checkout, or, in a linked worktree (which has no copy of the
git-ignored file), the main worktree's, and passes it as
`--env-file=<path>`; `--env-file=<path>` chooses another, and `--env-file=`
none. It is never the reviewed repository's: a change under review must not
choose its own reviewer, or where its report goes. A program that runs
`review.sh` with settings of its own, as a supervisor does, passes
`--env-file=` so that a checkout's `.env` doesn't fill in what it left unset.

The file is parsed, never sourced, since it may hold other tools' secrets:
only `SLOP_REVIEW_*` lines are read (`KEY=VALUE`, an optional `export `,
`#` comments, values optionally in `''` or `""`, taken literally with no
escapes or `$VAR` expansion), and a provider's API key is never taken from
it. `SLOP_REVIEW_INTENT` is refused there: an intent is one change's, and a
relative path in the file would not be relative to where you ran
`review.sh`. Values are never logged; stderr names the keys a run took from
it.

## Fallback

A fallback is a second provider a session is redone on, from the start,
when the primary fails it with one of the chosen failure classes:
`usage_limit` (the default), `credits`, `auth` or `backend`
(`providerconfig.TriggerClasses`). Anything else (a config mistake, running
out of turns, an error not recognised as one of those) fails the run as
before. A primary that can't start at all, its login gone, takes the
fallback for every session if `auth` is chosen. slop-review never switches
provider by itself: only to a fallback someone configured.

It comes from one of two places, never both:

- the central provider config, on a run that reports to a server that has
  one (see Reporting); it wins unchanged.
- otherwise, the local settings: `SLOP_REVIEW_FALLBACK_PROVIDER`,
  `_FALLBACK_MODEL`, `_FALLBACK_REASONING_EFFORT` and `_FALLBACK_ON`
  (comma-separated classes), or `--fallback-provider`, `--fallback-model`,
  `--fallback-reasoning-effort` and `--fallback-on`. They are built into the
  same `providerconfig.Settings` a central config carries, so the same
  validation (a provider other than the primary, classes from the list
  above), defaults and run-time path apply. For example, in the `.env`:

  ```
  SLOP_REVIEW_PROVIDER=codex
  SLOP_REVIEW_MODEL=gpt-5.6-luna
  SLOP_REVIEW_REASONING_EFFORT=xhigh
  SLOP_REVIEW_FALLBACK_PROVIDER=claude
  SLOP_REVIEW_FALLBACK_MODEL=claude-haiku-5-5
  SLOP_REVIEW_FALLBACK_REASONING_EFFORT=xhigh
  ```

`--provider`, `--model` or `--reasoning-effort` make a run a local one-off,
and a one-off runs without the `SLOP_REVIEW_FALLBACK_*` fallback: that was
chosen to back up `SLOP_REVIEW_PROVIDER`, not whatever the command line
names. The fallback flags give a one-off its own, taken from the command
line alone (`--fallback-provider=codex` never picks up a
`SLOP_REVIEW_FALLBACK_MODEL` meant for claude). Likewise a `--provider`
naming another provider than `SLOP_REVIEW_PROVIDER` (or its default) leaves
out `SLOP_REVIEW_MODEL` and `_REASONING_EFFORT`, which were chosen for that
one: it takes `--model` and `--reasoning-effort`, or its own defaults.

When a fallback is taken, stderr says why (the primary's error), the output's
`.meta.fell_back` has `from`, `to` and `class`, each of `.sessions[]` says the
provider and model it ran on, and the review carries a warning. A run that
reports records it as the run's `fallback`.

A program that runs reviews for its agents can give them logins of their own,
rather than those of the user it runs as, by pointing `CLAUDE_CONFIG_DIR`,
`CODEX_HOME` and `PI_CODING_AGENT_DIR` at directories it owns and passing API
keys and Claude Code's token (`CLAUDE_CODE_OAUTH_TOKEN`) in the environment. `HOME` is left as it is: the denylist above is taken
from it.

A `claude` review is not given the other `CLAUDE_CODE_*` variables, which a
parent Claude Code session sets for its children, except those it signs in or
reaches its provider with (Bedrock, Vertex, a gateway, a proxy, ...): see
`userVars` in `internal/claudecli`.

## Reporting

Optional, and off unless `SLOP_REVIEW_REPORT_URL` (`--report-to`) is set:
unset, nothing is sent anywhere and the review needs no server. Set, along
with a token, each run, a failed one included but not one stopped by Ctrl-C
or SIGTERM, is posted to that URL, which must be a server speaking the
`report/` contract. The URL must be https unless its host is loopback, and
must not carry credentials. A URL without a token sends nothing: each run is
a reporting failure (below), spooled until a token is set.

Before reviewing, a reporting run asks the server for its central provider
config, which wins over the local settings when the server has one (see the
fallback section above); `--provider`, `--model` or `--reasoning-effort`
skip it.

The token is either:

- `SLOP_REVIEW_REPORT_TOKEN`, a fixed bearer token, read from the
  environment or the `.env`. It has no flag, so it can't land in shell
  history; or
- `SLOP_REVIEW_REPORT_TOKEN_COMMAND` (`--report-token-command`), for a token
  that expires. It is an executable, by path or name on PATH, whose stdout
  (trimmed) is the token. It is run before every request that needs one
  (post, spool retry, provider-config fetch, label), with a 15 second limit.
  Arguments may follow, split on whitespace; there is no shell, so no
  quoting or expansion. If the whole string is the path of an executable
  file it is run as is, so a path with spaces works on its own; otherwise it
  is split, and a path with spaces needs a wrapper script.

If both are set, the explicit `SLOP_REVIEW_REPORT_TOKEN` wins and the command
is ignored, with a warning saying so: whatever runs the review may set the
command for every run, and your own token must not break the review. A
command that fails, times out or prints nothing (or more than one token) is
a reporting failure like an unreachable server.

A run is filed under the repository its git remote names
(`SLOP_REVIEW_REPORT_REMOTE`, `--report-remote`, default `origin`), or
under `SLOP_REVIEW_REPORT_REPO` (`--report-repo`) when set. A run with
neither is neither sent nor spooled, and a warning says which to set.

Reporting never changes a review's outcome. A run that can't be delivered
(an unreachable server, a 5xx, 401 or 429, a missing or failing token) is
spooled under `SLOP_REVIEW_REPORT_SPOOL_DIR` (`--report-spool-dir`; by
default `slop-review/spool` in the user cache directory, `~/.cache` on
Linux) for a later invocation to retry, and a warning says why; one the
server rejects outright (any other 4xx) is warned about and not spooled.
The token command's output is never logged; only its stderr's first line
appears in the warning, with the token scrubbed.

`slop-review label` needs both the URL and a token.

## Tests

`test.sh` and `report/test.sh`: plain Go (gofmt, vet, race-enabled
tests), plus `review.bats` and the shellspec suite (`spec/`) for the wrapper
script. Neither needs Docker or a model.
