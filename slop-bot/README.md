# slop-bot

slop-bot is a local daemon that runs a coding agent on each ticket, for the
ticket's whole life. One binary is the daemon and the CLI. The daemon runs
as a per-user service (systemd on Linux, launchd on macOS) and talks to its
CLI over a unix socket.

For each ticket, an agent:

- refines the ticket, and sends risky decisions to a human (`discuss`)
- works in its own git worktrees
- reviews and opens PRs as your own briefing or the repo's agent instructions say, and merges only when the ticket has `AutoMerge`
- decides when the ticket is done

Tickets default to local SQLite storage. [GitHub Issues](docs/github_issues.md) can back the same queue across multiple repositories, and
[a slop-tickets server](docs/slop_tickets.md) can share one queue between several machines. A person drives
everything through the `slop-bot` CLI, typically from a controller AI
session.

## Harnesses and drivers

A harness is a coding-agent CLI. A driver is how slop-bot drives it.

| Harness (`harnesses.<name>`) | Driver | Notes |
| --- | --- | --- |
| `claude-code` | `stream-json` | |
| `codex` | `app-server` | |
| `pi` | `rpc` | |
| `agy` | `tui` (in tmux) | agy's own TUI in slop-bot's tmux server (`tmux -L slop-bot`); needs tmux. Its sessions outlive a daemon restart, and `attach` joins them. On a consumer Google sign-in, see `doctor`'s terms warning; `api_key_opt_in` with `GEMINI_API_KEY` runs it on a key instead |

The merge guard covers all four ([merge guard](docs/merge_guard.md)).

## Quickstart

You need `git` 2.36 or later and at least one harness CLI, signed in. See
[prerequisites](docs/dev_setup.md#prerequisites) for per-OS install lines.

```sh
# Check the machine, write a commented config and a stub briefing, install
# and start the service. Repeatable: it keeps your edits.
slop-bot install --harness claude-code --repo myrepo="$HOME/src/myrepo"

# File a ticket and assign it to yourself, so an agent picks it up.
slop-bot ticket create --title "Fix the flaky login test" \
  --repo myrepo --assign --body "login_test.go fails about 1 run in 20"

slop-bot status                  # every agent: ticket, state, last activity, note
slop-bot watch <agent|ticket>    # follow one live
slop-bot tell <agent|ticket> "use the existing retry helper"
slop-bot asks                    # questions agents are waiting on
slop-bot tell <agent> "yes, use A" # a user tell is the answer to an open ask
```

`slop-bot doctor` re-checks the machine at any time, and changes nothing.

`slop-bot attach <agent|ticket>` takes an agent's session over in its
harness's own TUI, in your terminal; quitting the TUI hands the agent back.
`slop-bot detach` hands it back from another terminal. `slop-bot tui` is a
live, read-only table of every agent, and `slop-bot transcript` reads an
agent's conversation. See [concepts](docs/concepts.md#attach-and-hand-back).

Worktrees that hold work outlive their ticket: `slop-bot worktrees` lists
them and `slop-bot worktrees clean <ticket>` removes them.

For the optional [web interface](docs/web.md), run `slop-bot install --web`
and `slop-bot web open`. It defaults to loopback and has no login.
Anyone who can reach the port has developer access.

## Upgrading

`slop-bot upgrade-build` builds the latest `main` from source (it needs Go),
replaces the binary the service runs, keeping the old one as
`<binary>.prev` and a copy of each database as `<db>.prev`, and restarts the
service. It refuses while an agent is in a turn unless you pass `--now`;
restarted agents are resumed. `--ref` builds a branch, tag or commit,
`--no-restart` leaves the restart to you (`slop-bot service restart`), and
`--dry-run` says what it would do. It prints the command that rolls back:
it stops the service, puts back the old binary and the databases' copies
(the new build may have migrated them past what the old one opens), and
starts the service again. Anything written to the databases since the
upgrade, tickets and comments included, isn't carried back: it is kept
beside them as `<db>.rolled-back`. See [CLI](docs/cli.md#setup-and-health).

On a Mac, `slop-bot upgrade-build --ref slop-bot-macos-ok` builds the last
commit on `main` whose macOS tests all passed: they run after a merge, so the
latest `main` may not have passed them. The tag stays put while they fail, so
check it is newer than what you run: an older build may not open your
databases.

## Documentation

- [Configuration](docs/configuration.md): every config key, its default, an
  annotated example
- [CLI](docs/cli.md): every command and flag, user versus agent commands
- [Concepts](docs/concepts.md): the agent lifecycle, declarations, slots,
  the autonomous loop, transcripts and retention, plan-limit holds, the
  briefing, and the trust model
- [Sharing a ticket](docs/sharing.md): publish one ticket as a GitHub issue
- [Several machines](docs/slop_tickets.md): tickets on a slop-tickets server, a
  second host, and moving there and back
- [Merge guard](docs/merge_guard.md): what it refuses, and how each harness
  enforces it
- [Dev loop](docs/dev_loop.md): native hot reload, isolated dev daemon and
  fast test commands
- [Team workflow](docs/team_workflow.md): lead/dev/reviewer roles, stages,
  review hand-off and the kanban/API/webhook config
- [Development](docs/development.md): repo layout, the test scripts and
  tiers, mutation testing, the fake harness, and how to add a harness
- [Prerequisites](docs/dev_setup.md): what a machine needs, per OS

## Several machines: what is still to be confirmed

A [second host](docs/slop_tickets.md) is tested as two slop-bots, each with its
own state, against a real slop-tickets server, all on one machine and with fake
agents. These need a real second machine, and haven't been tried on one:

- **The network:** the server on a Tailscale address, reached from the other
  machine with its own token, and `slop-bot doctor` passing there.
- **Dropped links:** the tailnet going down, or the machine sleeping and waking,
  rather than the server being stopped. Agents should carry on, and the feed
  should catch up by itself.
- **The setup:** the guide followed from nothing, with that machine's own harness
  logins, `gh` login and clones, and slop-bot's service starting at boot.
- **Real work:** an agent that takes a ticket there, then pushes and opens a PR
  as you.
- **What it provides:** a ticket with `--need gpu` using the GPU. slop-bot takes
  `host.provides` at its word and doesn't look for the hardware.
- **Upgrades:** the server first, then each host, with the hosts on different
  versions in between.

## Where files live

`slop-bot paths` prints the resolved locations. They follow the XDG Base
Directory spec on Linux and macOS alike; see
[configuration](docs/configuration.md#where-slop-bot-keeps-its-files).
