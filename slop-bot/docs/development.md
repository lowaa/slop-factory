# Development

Read the repo's `CLAUDE.md` first: it sets the conventions (testify,
injected `*slog.Logger`, `Close()` on owners, no timing-based waits, negative
test runs). This file is slop-bot's part. For the tools to install, see
[prerequisites](dev_setup.md). For the native hot-reload daemon and fast
targeted test loop, see [the dev loop](dev_loop.md).

slop-bot is a Go module (`github.com/lowaa/slop-factory/slop-bot`) in the
repo's `go.work`. Tests use go-server-kit's `clock` package's fake clock, never
`time.Now`, and run with `t.Parallel()` and `-race`.

## Repo layout

| Path | What |
| --- | --- |
| `cmd/slop-bot` | the one binary: daemon and CLI |
| `cmd/fakeharness` | the fake harness as a standalone binary |
| `cmd/scripted-model` | the scripted model server as a binary, for tier 2's containers |
| `internal/cli` | every cobra command, and the generated agent CLI reference |
| `internal/config`, `internal/paths` | the config file and XDG locations |
| `internal/daemon` | the daemon's components and HTTP routes, started and stopped in order |
| `internal/control` | [the CLI–daemon API](#the-clidaemon-api)'s server and client: the unix-socket transport, peer-uid check, agent tokens and caller policy |
| `internal/webapi`, `webapi/` | [Opt-in browser API](web.md), schema and generated bindings; `webapi/proto/slopbot/v1` is the CLI–daemon API's schema |
| `internal/api` | the CLI–daemon API's calls and their Go types; `gen` (generated), `rpc` and `wire` bind them to its schema |
| `internal/agents` | the manager: scheduler, agents (each a machine run by an actor), verbs, messages, plan limits |
| `internal/agentspec` | validates a ticket's harness, model and effort |
| `internal/briefing` | the built-in briefing template and its renderer |
| `internal/tickets` | the ticketing backends: [`github` (GitHub Issues)](github_issues.md), `remote` ([a slop-tickets server](slop_tickets.md)) and the factory (`backends`) that picks one from the config. The `TicketingSystem` interface, the rules, the event policy, the `conformance` suite and `local` (the SQLite store) are the repo-level `ticketing` module |
| `internal/githubapi`, `internal/sharing` | the `gh api` client, with an in-memory GitHub for tests (`githubtest`); and [sharing a ticket as an issue](sharing.md) on it |
| `internal/githubwatch` | [what others do on GitHub](sharing.md#what-others-do-on-github), polled into the user's inbox |
| `internal/hosts` | what one of several hosts makes of a ticket: whether it can work it, and which other does |
| `internal/ticketmove` | `ticketing check`'s comparison of two ticket stores |
| `internal/state` | `state.db`: agents, messages, events, cursors, transcripts index, pruning, what a ticket purge deletes (a new table with a `ticket_id` or `agent_id` fails a test until `PurgeTickets` covers it) (goose migrations in `migrations/`, numbered, with `LATEST` naming the last: see [CONTRIBUTING.md](../../CONTRIBUTING.md#database-migrations)) |
| `internal/worktree`, `internal/gitx` | per-ticket worktrees and the git command runner |
| `internal/transcript/store` | the transcripts kept: a library over the harnesses' readers, and the retained-copy archive |
| `internal/harnesstest` | the harness adapters tested with slop-bot's own parts: the merge guard, tier 2's pins, a fifth harness |
| `internal/doctor`, `internal/setup`, `internal/service` | `doctor`, `install`'s config and briefing stubs, and the daemon's service, which go-service-kit installs and controls |
| `internal/upgrade` | `upgrade-build`'s sparse checkout, build, database copies, binary swap and rollback command; `upgradetest` is the fixture repo its tests build |
| `internal/lifecycle` | components with ordered `Start` and `Stop` |
| `tier1/` | the tier 1 Dockerfile (and its `.dockerignore` allowlist) |
| `tier2/` | the tier 2 Dockerfile, `harness_versions.env`, `install_agy.sh`, and `run_tests.sh`, its default run |
| `quality_baseline/`, `deadcode/`, `mutation_baseline/` | ratchet baselines (mutation: `score.txt`, and `packages.txt` naming the packages a run covers) |

The harnesses are the repo-level [`harness` module](../../harness/README.md),
which other apps share: the `AIHarness` and `Conversation` interfaces, the
driver kits, the adapters, the conformance suite, the fake harness and the
scripted model. It knows nothing of slop-bot, which gives it what is its
own (the tool gate, the client version, the hook commands) through
`registry.Deps` and the harnesses' fields.

## The scripts

All run from `slop-bot/`. CI runs `test.sh` and `quality.sh` in one job, the
Go suite once (`SKIP_GO_TESTS=1` leaves `test.sh` its lint, and `quality.sh`
runs the suite with coverage), `tier1.sh` in another, `tier2.sh` in its own
workflow, and the macOS job on `main`;
`scan.sh` is run locally. Before pushing, per the repo's `CLAUDE.md`, run
`dev-tools/lint/lint.sh --changed` from the repo root, then `test.sh`,
`scan.sh` and `quality.sh`.

The agent machine's exhaustive exploration (`internal/agents/agentfsm`'s
`explore_test.go`: every event in every reachable configuration, checked
against the invariants) takes a few minutes under `-race`, so it is opt-in
(`SLOP_BOT_EXPLORE=1`): `test.sh` and `quality.sh` skip it, the
CI's tier-1 job runs it on every slop-bot change, and the mutation
run turns it on (`mutation_baseline/env`). Run it after changing the machine's definition:
`SLOP_BOT_EXPLORE=1 ./test.sh -count=1 ./internal/agents/agentfsm`.
The mutation run also sets `SLOP_BOT_MUTATION=1`, under which tests fail
fast (`harness/testwait`'s limit is 10s, `internal/agents`' test binary
ends at the first failure, and `agentfsm` explores only once its quicker tests
pass); it is not for ordinary runs.

| Script | What it runs |
| --- | --- |
| `test.sh [go test args]` | the linters and the deadcode check (`dev-tools/lint/go.sh`), `gofmt -l`, `go vet`, then `go test -race ./...`. Arguments replace `./...`, so `./test.sh -run TestScheduler ./internal/agents` filters. |
| `scan.sh` | the repo's security scan: `scan_go` and `scan_secrets` (`dev-tools/security/README.md`), SARIF to `$SCAN_REPORT_DIR` |
| `quality.sh` | coverage, complexity and test time, ratcheted against `quality_baseline/` (`dev-tools/quality/README.md`). `--sync` when a package is new, moved or gone (an improvement is left to the weekly quality-prune run), `--rebaseline --only=<measure>` only for a deliberate regression, `--report` for the full reports. |
| `tier1.sh` | the same tests as `test.sh`, and the `harness` module's, in a Docker container: a clean Linux with git and tmux, an unprivileged user, no network. A second run, as root, covers the control socket's peer-uid check against another uid, which skips elsewhere |
| `tier2.sh` | the real harness CLIs driven through the harness adapters, and through a real daemon, against the scripted model |

Mutation testing is repo-wide tooling, not a slop-bot script:
`dev-tools/mutation/mutation.sh slop-bot` (see [below](#mutation-testing)).

### Tier 1

`./tier1.sh [go test args]` builds `tier1/Dockerfile` and runs `go test -race
-count=1` offline in it; arguments filter as in `test.sh`, and a filtered run
skips the root-only second run. `ATTACH=1 ./tier1.sh` is a shell in that image
with `slop-bot`, `harness` and `ticketing` mounted, for iterating. It is not a substitute
for `test.sh`, which also runs the linters.

### Tier 2

Tier 2 runs real Claude Code, Codex, pi and agy binaries, with the scripted
model answering for the model: no credential and no tokens. The scripted
model speaks the Anthropic, OpenAI (responses and chat) and Gemini wire
APIs; agy is driven against its scripted Gemini model. In Docker there is
no network either; natively, agy still posts its telemetry to Google (no switch
for it was found), though never a model request. The tests are opt-in
(`SLOP_BOT_TIER2=1`), so `test.sh` skips them. CI runs it on changes to the
harness code, weekly, and on demand; a second job runs each harness at its
latest release, as a signal rather than a gate.

It has two parts. The conformance suite (`harness/conformance/scripted`)
drives each adapter directly. The daemon scenarios (`TestTier2Scenarios` in
`internal/cli`) run a real daemon in-process with each harness, the scripted
model making the agent run the real CLI from its shell: ask and answer,
`status set`, a mid-turn `tell`, the merge guard and `tell --merge`, an attach
through the harness's own TUI under a pty, and a daemon restart. Each
harness's setup (temp config dirs, dummy keys, its shell tool) is one
`scripted.Target`, which both use. Filter with e.g.
`./tier2.sh -run 'TestTier2Scenarios/pi/attach' ./internal/cli`.

| Invocation | What |
| --- | --- |
| `./tier2.sh [go test args]` | in Docker, each harness at its pin in `tier2/harness_versions.env`, source baked into the image, `--network none` |
| `ATTACH=1 ./tier2.sh` | a shell in that image, offline, with `slop-bot`, `harness` and `ticketing` mounted, for iterating |
| `NATIVE=1 ./tier2.sh [args]` | on this machine with the harnesses installed (a missing one skips); each gets a temp config dir or `HOME`, so yours are untouched |
| `HARNESS_LATEST=1 ./tier2.sh` | each harness at its latest release instead of the pin |

The tested version ranges, which `doctor` and the drivers check, are each
harness's descriptor's `Tested` (`harness/<name>/descriptor.go`;
tmux's is `versions.Tmux`). To bump a harness:

1. Edit its line in `tier2/harness_versions.env`. agy's pin is four lines,
   bumped together: its version, the release in its download URL, and the
   two SHA-512s, all from its release manifests (see the file).
2. Codex only, with the new codex on `PATH`: regenerate its protocol types
   (`go generate ./codex/protocol`, in `harness/`) and re-record the
   codec's fixtures (`harness/codex/testdata/README.md`).
3. Run `tier2.sh`, and the live tests (see Live test gates) on the new version.
4. Once they pass, move the descriptor's `Tested` range to take the new pin.
5. Commit all of it together, with whatever the new release changed.

pi 1.11.x and 1.12.x were checked against the scripted model only, not a live
one. The live test (`SLOP_BOT_LIVE_PI=1`) hasn't been run on either, and
`harness/pi/testdata` is still 1.4.0's. Over the same scripted conversation,
1.11.0 wrote the same records as 1.4.0, with two fields added and none changed
or missing. 1.12.0 changed nothing in rpc mode, sessions, flags or the agent
loop.

`./test.sh` checks that each pin is inside its harness's `Tested` range and
that Codex's protocol was generated from the pinned version
(`internal/harnesstest/pins_test.go`), so a forgotten step 2's
`go generate` or step 4 fails there; nothing checks the fixtures' version.

### Mutation testing

Coverage says the tests ran a line; mutation testing says whether they would
notice it being wrong. `dev-tools/mutation/mutation.sh slop-bot` mutates
`mutation_baseline/packages.txt`'s packages (`internal/agents` with the
packages under it, `agentfsm` and `agentstore` among them,
`internal/control`, `internal/mergeguard`, `internal/retention` and
`internal/state`) and ratchets each
package's score against `mutation_baseline/score.txt`: a drop of more than 2
points fails, and a new package must reach 80%. It is slow, so it runs weekly
and on demand (`.github/workflows/mutation.yml`), never on a pull request.
`--report` lists the survivors, `--prune` tightens the baseline after an
improvement, and `--rebaseline` is for a deliberate loosening, saying why in
the commit. Details: `dev-tools/mutation/README.md`.

### macOS

The `slop-bot-macos` CI job builds, vets and runs `go test -race ./...` on a
Mac runner, for what only runs there: the peer-credential check
(`LOCAL_PEERCRED`), launchd, the `$TMPDIR` socket-path limit and the BSD
tools. It has no linters or Docker suites. It runs on `main` after a merge, or
on a pull request labelled `macos`; a failure on `main` opens an issue
([macOS jobs](../../CONTRIBUTING.md#macos-jobs)).

## Concurrency in `internal/agents`

The pool (agents, the slot queue, parked agents, starts in flight,
attached CLIs' streams, and whether the manager is stopping or
the host is cordoned or drained) belongs to one
goroutine, the `slotScheduler` (`pool.go`). Everything else asks it: a
request runs on its goroutine and replies, so a check and the act on it are
one step. A request's work is quick and never asks the `slotScheduler` for
anything itself. The stop is a phase of the pool (running, stopping,
fenced), not a flag each caller reads.

Each agent is its machine (`agentfsm`) run by a `chartactor` actor
(`agent.go`): everything that happens to it is an event on its mailbox, one
at a time, and what the machine decides comes back as effects
(`effects.go`), quick ones run on the actor, slow ones as work it tracks,
whose outcomes are events again. Nothing else touches an agent's state:
others read the status it publishes after each event (`agentfsm.Status`),
which may be one event old, so whatever acts on it the machine checks
again. An effect or the actor never waits on the `slotScheduler` holding
anything the `slotScheduler` waits on, and the `slotScheduler` only posts
to agents, never calls them. `syncLocks` keep one sync of a ticket at a
time.

## Adding a state or event

The agent machine is `internal/agents/agentfsm`; read
[the agent machine](concepts.md#the-agent-machine) first. The machine is pure
(it decides, and asks for effects); the daemon runs the effects.

| What | Where |
| --- | --- |
| states (`State`) and the persisted-leaf table | `states.go`; the tree itself is `states()` in `definition.go` |
| events (`Kind`, one type per event) | `events.go` |
| transitions, grouped in families (`activitySettle`, `lifecycleAttach`, ...) | `definition.go`, in its `transitions()` list |
| guards (named, pure predicates on the context, event and regions) | `guards.go` |
| actions (change the context and emit effects) | `actions.go` |
| context | `context.go`; a new field goes in its `Clone` too |
| effects, the machine's requests | `effects.go` |
| running an effect, outside the package | `internal/agents/effects.go` |

To add a state or event:

1. **Define it.** A state gets an id and a `stateNames` entry in `states.go`,
   and a node in `states()`; a Lifecycle or Turn state goes in the explorer's
   `Reach` list (`exploration` in `agentfsm/explore_test.go`) so it is checked
   to be reachable;
   an Activity leaf that is persisted also goes in the `persisted` table, which
   maps to a `state.AgentState` by name, never by position. An event gets a
   `Kind`, a name in `kindNames` and a type with a `Kind()`.
2. **Say what takes it.** Add transitions in the right family, with a name (an
   Activity transition's name is the reason `state.db` records), a guard when
   it depends on anything, and an `Else` or an explicit `Ignore` for the rest.
   Put a rule on the group (`Live`, `Between`, `Overridable`) rather than
   repeating it on each leaf. A guard is a pure function: a fact the machine
   doesn't have (a store read) comes in on the event, or as an effect whose
   outcome is an event, as `LoadSettleFacts` does.
3. **Classify a new effect** in `effectClasses`, the table in
   `internal/agents/effect_failure_internal_test.go`: `noIO`, `ownEvent` (its
   failure comes back as its own event) or `owedWrite` (the outbox holds and
   retries it). The test fails on an effect that is missing, and an
   `owedWrite` needs a case that injects its failure. The effect's runner goes
   in `internal/agents/effects.go`. A fact the owner sets when it only *posted*
   an event breaks the rule in
   [facts are set only from committed steps](concepts.md#facts-are-set-only-from-committed-steps).
4. **Tell the tests.** `staticEvents` and `genEvents` in
   `agentfsm/exhaust_test.go` list the events the explorer fires: add a new
   one, and to the table in `names_test.go` that pairs each event with its
   kind. `TestSettlingDecidesEveryKind` and the names test fail until every kind
   has a transition in `Settling` and a name.
5. **Run the explorer.** It fires every event in every configuration the agent
   can reach, and checks the invariants, that no two guards pass together, that
   no two regions conflict, and that every state is reached. It is opt-in
   because it takes a few minutes:
   `SLOP_BOT_EXPLORE=1 ./test.sh -count=1 ./internal/agents/agentfsm`.
6. **Regenerate the diagram:** `go generate ./internal/agents/agentfsm` (or
   `go test -run TestGolden -update ./internal/agents/agentfsm`). It rewrites
   `testdata/agent.mmd` (the Mermaid diagram), `testdata/agent.txt` (every
   transition in words) and the directory's `.gitattributes`, which marks them
   generated. Read the diff: it is the change to the machine. `TestGolden` fails
   on a stale one, so CI catches a forgotten run.

Add a table test beside the transition for what it does, and run it against
broken code to watch it fail, as for any test. A new state also changes what
[concepts](concepts.md) says: update its tables.

## The CLI–daemon API

The CLI and the daemon speak [Connect](https://connectrpc.com) RPCs over the
daemon's unix socket. The schema is `slopbot.v1`, in
`webapi/proto/slopbot/v1`; `internal/api` declares each call once
(`routes.go`), binding its RPC to the Go types that commands and handlers use
and `--json` prints. `internal/control` serves and calls them.

- **Who may call a method** is its `caller` option in the schema.
  [go-server-kit's `web/rpc`](https://github.com/lowaa/go-server-kit/tree/main/web/rpc)
  holds every call to it, before its request is read. A method
  without the option stops the daemon (and every daemon test) from starting.
- **The Go types map to the messages by JSON field name** (`internal/api/wire`).
  The daemon checks the whole mapping as it starts, so a field on one side
  only fails there. Values that say what a call acts on (`control.Params`) are
  the request's first fields, in order.
- **Errors** are Connect errors with an `ErrorDetail`: the code from the
  daemon's registry, and the request id its log has. The kit adds a detail of
  its own, which no client reads: older builds know only ours. A handler
  that panics is the kit's to answer: an internal error with no code of ours,
  whose text names the request in the log.
- **A call's limits** come from its route: its `MaxBody`, and a little longer
  than its `Timeout`, so that it is the client that gives up.
- **A stream's first message** is always `opened`. A stream that ends without
  an error was finished by the daemon; any other end is a lost one, which
  follows resume.
- Services are split so that a proxy could forward or refuse a whole one by
  name. Only the peer-uid check is the socket's own. The kanban page is given
  the calls it makes, [on the web listener](web.md#the-kanbans-calls).

To add a call: add its method, with a `caller`, and its messages to the
schema, run `webapi/generate.sh`, declare the route in `internal/api/routes.go`,
and serve it with `control.Handle`. `webapi/check.sh`, which `quality.sh` runs,
lints the schema, checks that the committed Go and TypeScript are what it
generates, and refuses a change that breaks a client built from `main`
(`buf breaking`).

The tools are pinned: buf (Apache-2.0) in `webapi/package-lock.json`, and
`protoc-gen-go` (BSD-3-Clause) and `protoc-gen-connect-go` (Apache-2.0) in
`webapi/buf.gen.control.yaml`, at the versions of `google.golang.org/protobuf`
and `connectrpc.com/connect/v2` in `go.mod`. The TypeScript, for the kanban
page, is `buf.gen.kanban.yaml`'s.

### Builds that differ

An agent's CLI and the daemon can be different builds: while `upgrade-build`
has replaced the binary and not yet restarted the daemon, and after a rollback
to `<binary>.prev`. No call may fail for it while both have the RPCs and speak
the same API version.

`api.Version` is the API's version, sent on every request and answer (the
`X-Slop-Bot-API` header). The daemon refuses a request carrying any
other version before its handler runs, and the CLI refuses an answer carrying
any other. Either way the CLI says which versions disagree, and to restart the
daemon (`slop-bot service restart`). `GetHealth` is the one call answered
whatever the version (`Unversioned` on the route): it reports the daemon's
`api_version`, and `upgrade-build`, which runs the old binary, waits on it for
the new daemon.

A build from before the RPCs shares no call with this one. The CLI takes an
answer without the `X-Slop-Bot-RPC` header, health's too, for such a daemon's,
and reports it as version skew in the same way. The daemon answers a path that
is no RPC with a JSON `no_route` refusal, from which an older CLI tells the
skew itself.

- **May change within a version:** what `buf breaking` allows. A new field in
  an answer must mean "unknown" when it's zero, as an older daemon leaves it.
  A daemon refuses a request with a field or a method it doesn't know, as
  version skew, rather than half-read it; so agents' own calls and the hooks
  must not start to need one in the release that adds it.
- **Bumps `api.Version`:** giving a field or method another meaning, or
  removing one. It refuses every call from the other build, so it fails
  agents' calls in the upgrade window.
- **Never:** a breaking change to `GetHealth` or `api.Health`. Fields are only
  ever added to it, and it stays `Unversioned`, so that a CLI of any version
  can learn what the daemon runs.

A bump is one line in `internal/api/api.go`. Its cost is a daemon restart
after the upgrade, which `upgrade-build` does anyway.

### Artifact transfers

The optional artifact commands use the private control socket, on
`ArtifactService`. A transfer is a stream: a first message says what it is,
then the bytes come in chunks. An upload has five minutes in all, and either
end of a transfer may take as long over one message.

- `UploadArtifact` starts with a title, the exact size in bytes and an
  optional repo. The daemon resolves the live worker and repo. The answer is
  revision metadata.
- `ListArtifacts` (of a ticket) and `GetArtifact` return metadata.
  `DownloadArtifact`, the user's alone, starts with the size and the SHA-256
  (lowercase hex).

Back up `artifacts.db` and the dedicated local objectstore directory
`objects/` together while stopped. SQLite reserves space before streaming.
A successful write publishes the digest and revision in one transaction.
The daemon holds the data directory lock when recovering unfinished
reservations at startup.

Worker publications in `revisions` retain the ticket, repo and agent IDs
independently of agent history. The developer owns inputs in `attachments`.
One with a `ticket` is an image from the kanban page, and is deleted with
that ticket.
Each table references `objects.id`. Store this UUID as
`conversation.ArtifactRef.RevisionID` for chat and feedback. Build an
`artifact.Reference` from that ID and the expected publication ticket
(empty for a private attachment). Recheck it with `Store.Resolve` or
`Store.OpenReference` at use time. A conversation link must separately
record the session and any explicit delivery grant. Receiving a UUID alone
grants no worker access. Keep a shared object until its final reference
expires. Put regenerable previews under the XDG cache directory keyed by
object ID. See [browser transfers](web.md#attachments-and-artifacts).

## Test patterns

**Hand-written fakes, real stores.** Behaviour the database decides runs
against a real SQLite (`sqlitextest`). Layers above use hand-written fakes
that return what they're given and record calls.

**The fake harness.** `harness/fake` speaks a minimal JSON protocol
and is scripted through its own control socket (`fake.Controller`): reply,
ask, hang, crash, ignore an interrupt, go quiet. It records what it
received and decides nothing. It registers as `fake/rpc` and `fake/tui` (the
latter in a per-test tmux server), so the manager and conformance tests run
without a real harness. `faketest` has the per-test rigs
(`faketest.RPCSubject`, `faketest.TUISubject`).

**The ticket server.** `internal/tickets/ticketservertest` builds the real
slop-tickets once per test binary and runs it as another host would. A package
that uses it calls `ticketservertest.Remove` at the end of its `TestMain`.

**The re-exec pattern.** A test that needs a child process makes the test
binary itself the child, so there is no build step and nothing to go stale.
The test's `TestMain` checks an environment variable and, when set, runs the
child's `main` instead of the tests:

| Variable | The test binary becomes |
| --- | --- |
| `SLOP_BOT_FAKE_REEXEC=1` | the fake harness (`faketest.Main`, used in `agents`, `fake`, and others) |
| `SLOP_BOT_CLI_REEXEC` | the `slop-bot` CLI, for `internal/cli`'s end-to-end tests |
| `SLOP_BOT_TEST_FAKE_CLAUDE=1`, `SLOP_BOT_TEST_FAKE_PI=1` | a fake `claude` or `pi`, so an adapter's launch, handshake and hand-over are tested without the real CLI |

The fake harness reads its wiring from `SLOP_BOT_FAKE_CONTROL`,
`SLOP_BOT_FAKE_ID`, `SLOP_BOT_FAKE_HOOK_CMD` and `SLOP_BOT_FAKE_TRANSCRIPTS`.

**Synchronise on events.** Tests wait on the event log, a channel or the
fake clock, never on sleeps.

**Bound waits with `harness/testwait`.** Its limit only stops a hang, and
fails the test saying what it waited for. It is one generous limit for every
test, since a loaded machine can make any step take many times longer: don't
pick a deadline of your own. Make a `testwait.Context` after the test's
setup, so that opening a database or starting a daemon doesn't use it up.
Where a timeout is the behaviour under test, keep it short, and let nothing
else race it.

**Start from a migrated database.** `sqlitextest.Open` and `Seed`
(`ticketing/sqlitex`), and `statetest.Seed` for a daemon's paths, copy one
that was migrated once per test binary: under `-race`, migrating from
nothing takes a second or more.

### Live test gates

Tests that spend plan usage or need a real login are skipped unless gated on:

| Variable | Runs |
| --- | --- |
| `SLOP_BOT_LIVE_CLAUDE=1` | the Claude Code adapter against the real `claude`, on your own login |
| `SLOP_BOT_LIVE_CODEX=1` | the same for Codex |
| `SLOP_BOT_LIVE_PI=1` | the same for pi |
| `SLOP_BOT_TIER2=1` | the scripted-model tests against the real CLIs (set by `tier2.sh`) |
| `SLOP_BOT_TIER2_CONTAINER` | set inside the tier 2 image, enabling the container-only checks (network isolation, pinned versions) |

Live runs are manual and not deterministic. Tests that need `tmux` skip when
it isn't installed.

## Adding a harness

A harness is one `AIHarness` implementation under one driver, described by
one `registry.Descriptor`. The core sees only `harness.AIHarness` and
`harness.Conversation` (`harness/harness.go`); everything else
that knows harnesses by name (config, agentspec, doctor, setup, the
daemon, the merge guard's hooks) reads the registry. Nothing else lists
them: a fifth harness registered in a test is taken up everywhere
(`internal/harnesstest/fifth`).

1. **Pick the driver kit.**
   - Programmatic (stdio, JSON lines): `rpcdriver`. Write a `Codec` for the
     protocol: `Open` (the handshake, returning the conversation id), `Send`
     (a new turn, or a steer when `midTurn`), `Interrupt`, and `Decode`
     (one stdout line to `harness.Event`s: `Ready`, `TurnStarted`, tool and
     text events, `TurnEnded` with an outcome, `LimitReport`, and
     `MessageRead` for a `Workspace` that asks with `TellRead`; and, through
     the `Wire`, the harness's version and any record kind it doesn't know).
     Write lines with `rpcdriver.WriteJSON`, passing the message a line
     carries. Report the harness's turn starts and ends as they come: the
     kit brackets them. A message the harness can't take yet (busy, or no
     turn to steer into) goes back to the kit with `Wire.Hold`, and
     `Wire.Retry` says when it can: the kit keeps it (requeued on exit) and
     sends it through `Send` again, at the latest when the turn ends,
     keeping a turn open for it. Implement `Oversizer` if a record it needs
     can be over 32MiB. Give it the `LaunchSpec`, the descriptor's `Tested`
     range, and, for hand-over, an `Attach` function returning the TUI
     command that resumes the same conversation. `rpcdriver` runs the
     process through `agentproc` and owns the `Conversation` contract
     (`harness.go`): turn bracketing, queued events and writes, held
     messages, the stopping state, and exit. `rpcdriver/rpctest` runs a
     codec in a real conversation with the test playing the harness.
   - TUI: `tuidriver`. Write a `Profile`: the launch `Command`,
     `InstallHooks` (session-only, never the user's config), the submit and
     cancel keys, screen `Markers` as the fallback (and `Gone` for a resume
     that found nothing), `Quit`, and `ParseHook`
     and `Reply` for the hook payloads. `ParseHook` reads a pre-tool hook's
     call into the canonical `harness.Call` with the descriptor's `Call`,
     and `Deny` refuses one. The kit pastes pointers while idle, never
     while a person is attached.
2. **Write the adapter** (`harness/<name>/`), embedding
   `adapter.Base` (`Binary`, `Environ`, `Logger`, `Clock`): `Name`,
   `Driver`, `Capabilities` (mid-turn steer; `OutlivesDaemon` and
   `Joinable` for a TUI whose sessions outlive the daemon and that a person
   joins; `ToolFree` if it can run a session with no tools, else `Start`
   refuses one with `harness.RefuseToolFree`), `Features` (the optional
   ones, each nil where it has none: `Adopt` for sessions that outlive the
   daemon, `Forget` for what it keeps outside the workspace, `Transcripts`
   for a `transcript.Reader` of its session files), and `Start` (build the
   launch spec from the `Workspace`: cwd, model and effort, briefing
   injected through the harness's system-prompt channel, `permissive`, and
   the environment from `Base.Env`, which passes the harness's own API keys
   alone, and only opted in). A resume that finds no conversation fails
   `Start` with an error wrapping `harness.ErrConversationGone`, so the core
   gives the agent up as gone rather than as a crash. Map what the CLI
   itself says: an rpc codec's `Open` handshakes until the CLI has looked
   (Claude Code's `initialize`, pi's `get_state`); a TUI that warns and
   carries on in a new conversation gets a `Markers.Gone` pattern, checked
   once a resumed session is ready. The conformance suite checks it.
3. **Describe it** in `descriptor.go`: an exported `Descriptor` with its
   `Name`; its `Drivers`, the first the default, each with `Build(*Deps)`
   (and a `Profile` for a TUI driver); the `Efforts` its CLI accepts (nil
   leaves them to the harness); `DefaultModel`; its `Binary` and `Install`
   hints per OS; the `Tested` version range; its `APIKeyVars`; its
   `ShellTools` and `MCP` naming (`harness.MCPUnderscored`,
   `harness.MCPSlashed`, or its own); a `SessionPrefix` for a TUI harness;
   its `Briefing` channel; `NoPermissionPrompts` if it can't run
   restricted; and doctor's `Probe` (in `doctor.go`: sign-in and model,
   spending no tokens, reported through the `registry.Prober`). Add it to
   the list in `harness/builtin`.
4. **Run the conformance suite.** `conformance.Run(t, func(t) *Subject)`
   needs a `Subject` (the harness, a fresh `Workspace` per test, a
   `Puppet`, and a timeout). It covers start, an idle and a mid-turn
   message, interrupt (and one while idle), stop idle, waiting, forced and
   with an ended context, resume, resuming a conversation that is gone
   (`Puppet.Missing` names one), a crash (idle and mid-turn), Send and
   Interrupt during a Stop and after the exit, concurrent mid-turn
   messages, turn pairing, a consumer that isn't reading, and, for a
   harness without `MidTurnSteer`, a mid-turn message as the next turn, and,
   for one without `ToolFree`, that it refuses a tool-free workspace. Run it
   against the fake for the kit (`fake_test.go`), and for the real CLI
   through `conformance/scripted` (the puppet drives the scripted model).
   Give it a `scripted.Target` constructor in `conformance/scripted/targets.go`,
   a `tier2Targets` entry in `internal/cli/tier2_test.go`, and its TUI's
   `tuiScript` (ready marker, quit command) in `tier2_tui_test.go`, so the
   daemon scenarios run it.
5. **Teach the scripted model the wire API** the harness uses
   (`harness/scriptedmodel`: Anthropic, OpenAI responses and chat, Gemini
   adapters exist), and add the harness to `tier2/Dockerfile` and
   `harness_versions.env`.
6. **Test the adapter's own parts**: codec tests from recorded protocol
   lines in `testdata/`, the transcript reader, and a fake CLI via the
   re-exec pattern. Add a `SLOP_BOT_LIVE_<NAME>` gated test.
7. **Merge guard**: one contract, `harness.ToolGate`, asked with a
   canonical `harness.Call{Kind: Shell|MCP|Other, Server, Tool, Command,
   Cwd}`. Wire the harness's pre-tool hook to `Deps.PreToolHook` (it runs
   `slop-bot hook pre-tool --harness <name>`, which reads the call by the
   descriptor's names), or put its approvals to `Deps.Gate` in-process as
   Codex does ([merge_guard.md](merge_guard.md)), and add a tier 2 test that
   a merge is refused.
8. **Briefing quirks**: the briefing data has a `HarnessNotes` field, rendered
   under "Notes for this harness". No adapter fills it yet; use it for
   behaviour agents should know of.

Keep generated code marked: a `.gitattributes` in its directory with
`* linguist-generated=true` (see `internal/doctor/testdata`).

## Orchestrator history

`internal/conversation.Open` opens and migrates `conversations.db` in the
data directory. Close the service when its owner stops. It stores local
history independently of any driver, browser or native transcript.
Existing installations need no conversion of worker records. Back up
the database with the other user data.

- Create any number of conversations in one immutable scope. Use
  `global` with an empty target, `repository` with a configured name,
  or `ticket` with the canonical ticket ID used by the ticket service.
  The caller resolves the target and validates access, workspace and
  harness capabilities before starting work. History remains readable
  when the target, directory or harness becomes unavailable.
- `Update` changes only supplied fields. Settings replace the whole
  selection and default to developer mode. Mode records intent and does
  not enforce permissions. Keep credentials out of settings. Clear
  `NativeID` with an empty string when resume state disappears. Changing
  harness clears it unless a replacement is provided. Only offer a
  continuation with saved context after an explicit user choice.
- `Append` accepts a user, assistant, tool or system message. Allocate
  a request ID per logical message within a conversation. An exact retry
  returns the original message with `inserted=false`. Reusing the key
  with a different role, text or ordered artifact list returns
  `ErrConflict`. This deduplicates storage. The runtime owns delivery
  and crash recovery. Validate access to each immutable artifact revision
  before attaching it. The store saves the revision ID without opening
  the object or granting access.
- IDs determine order, including on a clock tie. Timestamps use UTC Unix
  nanoseconds. `History` returns up to 100 messages in reading order.
  Start with `before=0` and use the oldest returned ID to move backwards.
  `List` walks newest creations first within one exact scope and archive
  state. Reuse `Next` with the same filter until nil. Search matches
  literal substrings of titles and bodies with SQLite ASCII case folding.
  New conversations and replies stay outside a traversal in progress.
  Refresh after changing a title, archive state or pin to see current
  membership. Treat cursor data and native IDs as private.
- Set `Live` while a session needs protection and reconcile it on
  recovery. The hold survives a crash. Reads, edits, replayed messages
  and native session changes leave activity unchanged. See
  [retention](concepts.md#transcripts-and-retention) for preview rules.

## Orchestrator runtime

With web enabled the daemon owns one `internal/orchestrator.Runtime`
and one conversation store behind the [browser chat API](web.md#orchestrator-conversations).
The CLI socket exposes no chat routes.

### Authority and workspaces

- Only submit as the developer. The runtime rejects agent principals.
  Never map a worker request to a user principal. Never accept a native
  ID, live flag, environment, executable or briefing from a client.
  Keep raw driver errors on the server, as they can include stderr.
- Developer mode is the default. Both modes run with the host user's
  tools and permissions, using the adapter's permissive setting and the
  configured API key opt-in. **Management is guidance only.** It asks
  the model to coordinate workers. It cannot prevent edits, commands,
  network access, developer CLI operations or merges. Neither mode is a
  sandbox. Show these facts before a user selects a mode.
- Each conversation has a separate chat identity. It receives no worker
  token, ticket assignment, inbox, merge grant or worker hook. Worker
  tokens, rules and scheduling are unchanged. Same-user processes have
  no OS isolation from one another. The runtime supports direct RPC
  children. TUI hooks and inbox delivery require worker credentials and
  are unavailable here. Unexpected permission requests stop the turn.
- Use an empty directory for the default or an exact absolute root.
  Global chats default to the workspace root and may select a configured
  repository. Repository chats use that repository. Ticket chats default
  to the workspace root and may select a repository on the ticket or
  its registered ticket worktree. Validation happens on each launch.
  A checkout is never created, repaired, leased or kept alive by chat.
  A running worker can still change or remove it. Scope selects context
  and the initial directory, without restricting later file access.

### Turn contract

Create a conversation for a new chat. Call `Submit` with its ID, a fresh
request ID and text. Two slots are reserved independently of every worker
limit. A busy chat or full pool rejects before storing the prompt.
Use `Direct` with the observed prompt ID to queue on a live turn.
A successful submission commits the user message
and live hold together. The caller's context ends at admission. Keep the
returned turn handle until `Done` closes and check `Wait` for the outcome.
A handle covers its turn and any queued follow-ups. Use `StopTurn`
with the current prompt ID for browser control. `Started` closes on the
driver's first turn start and may never close on failure. Match it against `Done`.

- `Kind` identifies a new conversation, requested native resume or
  explicit continuation. A successful handshake saves the native ID
  before delivery. Assistant text and tool names go to history. After a
  successful turn the event loop starts the next queued prompt in the same
  process. With no pending work or on failure it stops the process, drains
  its events and releases the slot. The next prompt resumes on demand.
- `Steer` is a best-effort user message during a running turn on drivers
  with turn-scoped steering. It can expire at the boundary. Its history
  entry records the request, without proof of consumption. Use a normal
  follow-up for work that must run. `Cancel` stops the turn and leaves
  its history available. Neither cancellation nor failure undoes tools.
- `Join` is more of the request that a turn is working on, or that waits in
  the queue. Unlike a steer it is never dropped. The session is started with
  `Workspace.TellRead`, so that the driver reports each message its model is
  given (`MessageRead`). A join goes into the running turn once the session
  has reported the turn's own prompt. What isn't reported read by the turn's
  end becomes the next turn. Codex drops such a message, so it is sent again.
  Claude Code and Pi begin a turn with it by themselves. A version that
  doesn't report gets it as the next turn. agy can't run a chat. Ticket agents don't ask for reports.
- Reusing a request ID never delivers twice. Refresh history on
  `ErrReplay`. Check for partial work before an intentional retry with
  a new ID. Shutdown cancels active turns. On restart a remaining live
  hold becomes an interruption notice, without resubmission.
- Missing native state requires a choice. On `ErrContinuation` offer a
  separate new chat or set `Continue` on a fresh request to start a new
  native session with recent history as context. This sends up to 32 KiB
  of quoted text from the last 100 messages, at most the final 4096
  characters of each. Changing the harness or directory clears native
  state. Settings cannot change during a turn.
