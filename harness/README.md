# harness

One Go interface over the coding agents' CLIs: Claude Code, Codex, pi and
agy. An app starts a conversation in a workspace, sends messages (mid-turn
too), reads events, interrupts, stops, resumes, and hands the conversation
to a person in the CLI's own TUI. slop-bot is built on it.

The root package is the contract, `AIHarness` and `Conversation`
(`harness.go`), and the tool gate an app may put before a harness's tool
calls (`gate.go`). The packages under it:

| Path | What |
| --- | --- |
| `registry` | the harness registry: one `Descriptor` per harness, which is all an app needs to know of a harness by name; `builtin` registers this build's |
| `adapter` | `Base`, what every adapter embeds: its binary, the environment its agents get, logger and clock |
| `agentproc` | an `os/exec` child in its own process group, with the harness environment (denylist) and exit capture |
| `rpcdriver` | the kit behind every programmatic driver |
| `rpchost` | runs a programmatic harness's process in its own tmux session, under `slop-bot rpc-host`: stdin on a pipe fed by the wrapper from a FIFO it holds open, stdout copied into segment files the app tails, the exit recorded in a file, and a handoff left for the app's next process to take the session up from (see [hosted harnesses](../slop-bot/docs/concepts.md#hosted-harness-processes)) |
| `tuidriver` | the kit behind every TUI driver, over `sessionhost` (tmux) |
| `claudecode`, `codex`, `pi`, `agy` | the real harness adapters. `agy` is a TUI harness: its `Profile` for `tuidriver`, with its hooks and briefing in a sidecar folder (see [agy](../slop-bot/docs/concepts.md#agy)) |
| `sessionhost` | the tmux session host behind `tuidriver` and `rpchost`: a tmux server on its own socket (`-L slop-bot`), started in a systemd scope of its own when the app runs under a user's systemd manager, so sessions outlive a restart of the app |
| `fake` | the fake harness, as `fake/rpc` and `fake/tui`, and its controller |
| `conformance` | the `Conversation` suite every harness runs; `conformance/scripted` runs it against the real CLIs |
| `driverkit` | what both driver kits share |
| `versions` | a CLI's version against its tested range |
| `transcript` | the common transcript model, and the `Reader` each adapter implements over its CLI's session files |
| `shellwords` | reads a shell command's words |
| `scriptedmodel` | a model server that plays back a script, for tests with the real CLIs ([README](scriptedmodel/README.md)) |
| `testwait`, `testexec` | bounded waits, and executable scripts, for tests |
| `cmd/gencodexproto` | generates `codex/protocol`, the Go types of Codex's app-server protocol |

The harnesses of a build are the descriptors `builtin` registers, in order:
the first is the default. [Adding a harness](../slop-bot/docs/development.md#adding-a-harness)
says how to write one.

## Tool-free sessions

`Workspace.ToolFree` asks for a session that can only read and write text,
for an app that puts untrusted text to a model (a summariser). Only a driver
with `Capabilities.ToolFree` runs one; every other refuses it with
`ErrToolFree`, which the conformance suite checks. pi's:

- starts pi with its tools, extensions, MCP servers, skills, prompt
  templates, context files and project settings off. `--no-tools` alone still
  lets a message run an extension's command;
- refuses to start on a pi outside the tested range, with a pre-tool hook
  (an extension), hosted in tmux, or with any command still loaded;
- ends the session, `Exited` carrying `ErrToolFree`, if pi reports that
  something ran, or says anything the driver can't understand. A call pi refused is not that: the turn goes on;
- can't be attached to, and refuses a file the model would need a tool to
  read.

It isn't a sandbox: pi still runs as the user, on their `~/.pi/agent`
settings and `models.json`. Turning extensions off also turns off pi's
built-in llama.cpp provider, so a local model is a custom provider in
`models.json`.

Two more settings suit such an app. `Workspace.Ephemeral` keeps the
conversation off the disk, so it can't be resumed or attached to, and
`Workspace.SystemPrompt` replaces the harness's own. A driver without the
capability refuses with `ErrUnsupported`. Only pi's has them.

## What stays out

The module imports nothing of slop-bot, only `ticketing/ident`'s ids and
principals. What an app decides comes in from outside: the tool gate's
verdicts, the client version Codex is told, the environment and the command
a hook runs. The names slop-bot's running sessions are found by (the
`slop-bot` tmux socket, the `SLOP_BOT_*` variables) are still the module's
own.

## Using it

Consumed through `go.work`. A consumer's `go.mod` also pins it for
`GOWORK=off` builds: after a change here, push it, then bump that pin
(`dev-tools/lint/README.md`, gopins). A consumer that requires it is
selected by `dev-tools/ci/affected.sh`, so its CI runs on a change here.

## Tests

`./test.sh` runs them: plain Go, and `tmux` for the session host's (they
skip without it). `conformance.Run` is the suite every harness passes: the
fake here, and the real CLIs, against the scripted model, in slop-bot's
tier 2 (`slop-bot/tier2.sh`), which also runs this module's tests in its
image, as `slop-bot/tier1.sh` does offline.
