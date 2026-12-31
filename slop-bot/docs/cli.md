# CLI reference

Checked against the cobra command tree built from `internal/cli` and each
command's `--help` output, hidden commands included (`go build
./cmd/slop-bot`). `slop-bot <command> --help` is always the final word.

## Global flag

| Flag | Meaning |
| --- | --- |
| `--config <path>` | the config file; default `slop-bot-config.yaml` under `$XDG_CONFIG_HOME/slop-bot` |
| `-o`, `--output text\|json` | how a command that prints data prints it: `text` (the default) for a person, `json` for a script. A command that follows a stream (`events`, `watch`, `transcript`, `inbox --follow`) prints one JSON value per line. |
| `--json` | the same as `-o json` |
| `-h`, `--help` | help for any command |

Commands that only acknowledge (`ask`, `done`, `status set`, ...) print the
same line either way, as do `install`, `uninstall` and `service install`:
they set the machine up, and what they print is for the person running them.

## Users and agents

Every command that asks the daemon something talks to it over its unix
socket; the ones that set the machine up (`install`, `uninstall`,
`service`, `upgrade-build`) work locally, and
`upgrade-build` refuses to run with an agent's token. The daemon decides
who is calling:

- no token means the user (the socket is mode 0700 and the daemon checks the
  peer's uid)
- an agent's `SLOP_BOT_AGENT_TOKEN` environment variable, set by slop-bot in
  the harness's environment, makes the call that agent's, scoped to its own
  ticket

Commands annotated `slop-bot/agent` are the ones agents may run. Exactly
those are listed in each agent's briefing, generated from the command tree.
The tables below mark them **agent**. Other commands are the user's. This is
advisory, not a security boundary: see
[concepts](concepts.md#the-trust-model).

Agents are refused, even on an agent command, from:

- setting `AutoMerge` (`--auto-merge`)
- `tell --interrupt`, `tell --merge` and `inbox --log`
- changing a ticket that isn't theirs, or moving one out of `discussion`
- cancelling a ticket that is neither their own nor one they filed
- reading `asks` and `discussions`: other agents' questions and tickets
- answering a permission ask (`allow`, `deny`): an agent would approve itself

Every route of the daemon's API declares who may call it: the user only, an
agent only (the verbs that act on the calling agent's ticket: `ask`,
`discuss`, `ready-to-merge`, `done`, `status set`, and `hook tui`), or either
(the `caller` option on its method in the
schema, `webapi/proto/slopbot/v1`). `asks`, `allow`, `deny`, `discussions` and `discussions resolve` are the
user's, as are `attach`, `detach`, `transcript`, `watch`, `worktrees` and
`autonomy on|off`. An agent following `events` (as `inbox --follow` does)
sees its own events whole, other agents' lifecycle events without their
payloads, and nothing of their conversations.

## Errors and versions

A refusal from the daemon names what was refused, and the CLI prints it.
Each refusal has a stable code (`not_your_ticket`, `user_only_route`,
`budget_used_up`, ...) in the JSON error body, for scripts. An internal
error's detail stays in the daemon's log: the CLI prints the request id it
is logged under. The daemon logs every refusal too, at `info`, under that
request id, with its route, status and code.

The exit code says what kind of failure it was, in the style of
sysexits(3), so a script or an agent can tell "the daemon is down, try
later" from "the daemon said no":

| Code | Meaning |
| --- | --- |
| `0` | success |
| `1` | the daemon refused (a conflict, a used-up budget, a state that doesn't allow it), a check failed (`doctor`, `install`), or any other failure |
| `64` | a command line slop-bot can't run: an unknown command or flag, the wrong arguments, a missing required flag |
| `65` | a request the daemon couldn't accept as given (`bad_request`, `ticket_invalid`, `spec_invalid`) |
| `66` | what the command names doesn't exist: no such agent, ticket or transcript |
| `69` | no daemon answers at the socket |
| `70` | the daemon failed internally; its log has the detail under the request id printed |
| `75` | the call timed out, or the daemon is stopping: try again |
| `76` | the CLI and the daemon are different versions (restart it: `slop-bot service restart`) |
| `77` | not allowed: an agent on a user's command, another agent's ticket, an unknown agent token |
| `78` | the config file or the runtime directory doesn't load |

A call that gets no answer is given up after 30 seconds, or 5 minutes for
those that wait on an agent resuming (`detach`, the hand-back after
`attach`, `worktrees clean`).

After an upgrade the CLI is the new build and the daemon the old one until
it restarts. If they speak different API versions, every call but `health`
is refused before the daemon acts on it, with how to restart. Between two
builds of the same API version, a request the daemon can't read is still
reported as the version skew it is. `health` and `doctor` warn whenever
the two differ.

## User commands

### Setup and health

| Command | Meaning |
| --- | --- |
| `install` | Run `doctor`'s checks and stop before writing anything if a required one fails. Otherwise write a commented default config and a stub briefing where there are none, install and (re)start the service, and print where everything is. |
| `uninstall` | Stop and remove the service, ending the agents' sessions. Config, briefing, tickets and state stay. |
| `upgrade-build` | Build slop-bot from source and replace the binary, keeping the old one as `<binary>.prev` and a copy of each database as `<db>.prev`, then restart the service if it runs that binary and is running. See below. Agents are refused it. |
| `retention preview` | Show local expiry candidates and holds under the config file. Reads existing databases without a daemon or migrations. See [retention](concepts.md#transcripts-and-retention). |
| `ticketing check` | Compare a `tickets.db` with a slop-tickets server's tickets, and check that each agent's ticket is there. `--file`, `--url` and `--token-file` default to this host's and the config's. Changes nothing, and exits 1 when anything differs. See [moving to a server](slop_tickets.md#move-a-hosts-tickets-to-a-server). |
| `doctor` | Check the tools, each configured harness (installed, a tested version, signed in, model usable), repos, workspace, how each repo with `watch_github` is heard ([polling or a webhook](sharing.md#polling-or-a-webhook), and its last delivery), the slop-tickets server and its token when tickets are on one, service manager, and that the shell and installed service agree on locations. Under "settings" it lists the config values derived from others (`max_live`, `retention.agents`, the autonomy budget) and what each `0` turns off. It warns of an XDG variable set to a relative path, which is ignored. Changes nothing, spends no tokens, and exits 1 when a required check fails. |
| `paths` | Show where slop-bot keeps its files, and where each came from, with a warning for an XDG variable set to a relative path (ignored, as the XDG spec says). |
| `health` | Check the daemon and report the web URL, the HTTPS address of `web.external_origin` if set, and the config when enabled, this machine's id, and the host's state while it is cordoned or drained. |
| `web open` | Print the running daemon's URL and config, then launch the local browser using `xdg-open` or macOS `open`. |
| `version` | Print slop-bot's version. |
| `daemon` | Run the daemon in the foreground until interrupted. The installed service runs exactly this. It logs to stderr at `log_level` ([configuration](configuration.md)); `SLOP_BOT_LOG=debug` (or `info`, `warn`, `error`) overrides that for one run. |
| `completion` | Generate a shell autocompletion script (cobra's). |

`install` flags:

| Flag | Meaning |
| --- | --- |
| `--harness <name>` | harnesses for a new config, repeatable (or comma-separated); the first is the default. Default `claude-code`. |
| `--web` | Enable the [web interface](web.md) on loopback where no web section exists. Keeps existing settings. |
| `--repo <name=path>` | a repo for a new config, repeatable. |
| `--binary <path>` | absolute path of the binary the service runs. Default: this one. |

`uninstall` flags:

| Flag | Meaning |
| --- | --- |
| `--purge` | also delete config, briefing, tickets, state and cache. It lists what it will delete and asks first. `workspace_dir` is never deleted: it may hold work in progress. The installed service is stopped and removed first; purge refuses only if a daemon started by hand still answers. |
| `--yes` | with `--purge`, delete without asking. |

`upgrade-build` fetches `--ref` into a blobless, sparse checkout under
`$XDG_CACHE_HOME/slop-bot/src` (cloned the first time, fetched into after),
holding only the modules the build needs: `slop-bot/` and the repo's other
workspace modules it requires, read from the checkout's own `go.work` and
`go.mod` files. It builds with the `go` on `PATH` (which, under
`GOTOOLCHAIN=auto`, fetches the toolchain `go.work` asks for), stamped with
`git describe --always --dirty`, into a directory beside the binary, and
checks the new binary answers `version` with that. Only then does it copy
`state.db`, `tickets.db`, `github.db`, `conversations.db` and `artifacts.db` to `<db>.prev` with
`VACUUM INTO` (using the service's paths when it runs the binary), keep
the binary as `<binary>.prev` and rename the new one over it: on any failure
before that, the binary is as it was. A symlinked binary keeps its link: the
file it points at is replaced. If the service runs that binary and is
running, it is stopped before the copy, so no write lands after it, and
started on the new build once the binary is replaced (or on the old one if
the copy or the replace fails); upgrade-build then waits for the daemon to
answer `health` as the new build.

The new build's daemon migrates the databases forward when it starts, and an
older binary refuses a schema newer than its own, so a rollback restores the
copies with the binary. upgrade-build prints the command that does it, and a
failed restart isn't rolled back by itself. The command stops the service
(if it runs the binary), moves `<binary>.prev` back, moves each database and
its `-wal` aside as `<db>.rolled-back`, renames `<db>.prev` back, and starts
the service. Anything written to the databases between the upgrade and the
rollback (tickets, comments, agent state) is not in the restored copy: it is
in `<db>.rolled-back`, which the new build opens, and isn't merged back. A
database that didn't exist at the upgrade is only moved aside. It needs git
2.36 or later and Go, refuses a cache directory another user can write to,
and runs one at a time.

The snapshot covers the artifact index only. Rollback leaves `objects/`
in place. For files published since the upgrade, the metadata stays in
`artifacts.db.rolled-back`. Back up the index and payload directory together
while the daemon is stopped.

| Flag | Meaning |
| --- | --- |
| `--ref <ref>` | the branch, tag or full commit sha to build. Default `main`. |
| `--repo <url>` | the repository: `https://`, `ssh://` (or `user@host:path`) or `file://`, without a password in it. Default `https://github.com/lowaa/slop-factory.git`. |
| `--binary <path>` | the binary to replace. Default: the one the installed service runs, else this one. |
| `--no-restart` | replace the binary, but leave the daemon on the old one until `slop-bot service restart`. |
| `--now` | restart even while an agent a restart would interrupt is in a turn (`starting`, `refining`, `working`), waiting on a permission ask, or attached, interrupting it. An agent whose session outlives the daemon (claude-code, codex and pi in tmux, and agy) doesn't count, unless it is `starting` or `attached`: it runs on through the restart, and the new daemon takes it back. Without `--now`, upgrade-build refuses before building, and again just before restarting; that is a check, not a fence, so a turn that starts in the moment between is interrupted too. Interrupted agents are resumed by their conversation id. |
| `--dry-run` | check git and go and say what would be built, replaced, copied and restarted, changing nothing. |

### Service

`slop-bot service` manages the systemd user unit (Linux) or launchd agent
(macOS). The unit runs `slop-bot daemon` with the paths and `PATH` resolved
from the shell that installed it.

| Command | Meaning |
| --- | --- |
| `service install [--binary <path>]` | Write the unit or plist, then enable and (re)start it. Re-run it after changing `XDG_*` variables or `PATH`. |
| `service start` | Start the installed service. |
| `service stop` | Stop it, ending the agents' sessions (each finishes its turn first; agy's, which a person may be in, run on); it starts again at the next boot or login, and resumes them by id. |
| `service restart` | Stop the daemon and start it again (or start a stopped one), on the unit as installed. Agents' sessions run on through it, mid-turn too, and the new daemon takes them back. |
| `service status` | Whether the service is installed, enabled and running. |
| `service uninstall` | Stop and disable the service, ending the agents' sessions as `service stop` does, and remove its unit. |

### Tickets

In [GitHub mode](github_issues.md) use `repo:number` for every ticket ID. On create, the first `--repo` names the project to file in.

`slop-bot ticket` is an **agent** command group, but `assign`, `refresh-reviews`, `move`, `share` and `unshare` are the user's.
Ticket ids are as `ticket list` prints them.

| Command | Agent | Meaning |
| --- | --- | --- |
| `ticket create --title <t>` | agent | File a ticket. |
| `ticket list` | agent | List tickets. |
| `ticket show <id>` | agent | Show a ticket, its blockers, its reviews (one per repo: URL and state), the harnesses its agents ran on, the debt items it pays down, and its comments. `-o json` carries the reviews as `reviews: [{repo, url, number, state, branch, checked_at}]`, as `ticket list -o json` does, the agents as `harnesses: [{agent, spec, state, started, ended, moved_to}]`, oldest first, and linked debt items as `debt` (as in `debt show -o json`). See [reviews](concepts.md#reviews). |
| `ticket set <id>` | agent | Change a ticket's fields. |
| `ticket comment <id> <text>` | agent | Comment: for product decisions, blockers and scope changes. |
| `ticket block <id> --on <blocker>` | agent | Make a ticket wait on another. |
| `ticket unblock <id> --on <blocker>` | agent | Lift a blocker. An agent may lift only blockers it added. |
| `ticket cancel <id> [--keep-blocked \| --unblock-dependents \| --replace-with <id>]` | agent | Cancel a ticket (agents: their own, unless it is in discussion, or one they filed). When unfinished tickets wait on it, it is refused until you [say what they do](concepts.md#cancelling-a-ticket-others-wait-on). |
| `ticket put-off <id> [--reason <why>]` | user | Say "not now" to an agent-filed ticket no one has taken: it leaves the Needs attention count and is listed on its own. `--undo` brings it back. See [putting a filing off](concepts.md#putting-a-filing-off). |
| `ticket delete <id> [--yes]` | user | Delete a ticket, its comments and its history for good. `ticket cancel` is the usual way to drop a ticket, and keeps the record. It shows the ticket and asks you to type `delete`; `--yes` skips that, for scripts. An agent's token is refused. The [safe deletion settings](configuration.md#keys) refuse deleting a ticket others wait on (`ticket_waited_on`) and a GitHub issue's ticket (`ticket_github_backed`): the refusal names the setting and how to change it. With the GitHub setting off, only slop-bot's copy goes and the answer says the issue stays. |
| `ticket refresh-reviews <id>` | user | Look the ticket's reviews up on its repos' forges now and print them. This updates the cache. The [periodic check](concepts.md#reviews) wakes the agent. |
| `ticket move <id> --harness <name> [--model <m>] [--effort <level>]` | user | Move a started ticket to another harness: its agent stops, its worktrees and branch are kept, and a new agent starts on that harness with a handover. A blank model or effort is the new harness's default. Refused for a harness that isn't configured or built, one at its plan limit, the spec the agent already runs, an agent a person has attached, and a ticket with no live agent. See [moving a ticket](concepts.md#moving-a-ticket-to-another-harness). |
| `ticket share <id> [--issue <n>] [--private-repo] [--yes]` | user | [Publish the ticket as a GitHub issue](sharing.md) in its first repo, and keep the issue's title, state and one status comment up to date. It shows exactly what will be published and asks you to type `share`; `--yes` skips that. `--issue` uses an issue there is already. `--private-repo` allows a private repo. |
| `ticket unshare <id>` | user | Stop keeping the ticket's issue up to date. The issue stays. |
| `ticket move <id> --off-host [--wip] [--timeout <duration>]` | user | Let one ticket go from this host for another that shares its tickets and [has what it needs](concepts.md#where-a-ticket-runs). Its agent is paused when its turn ends; the host's others carry on. Then its branches are pushed, a handover is posted on it, its claim is released, and its agent and worktrees here go. This host doesn't take it back by itself. Waits to say how it went, showing what it waits for on stderr; interrupted, the move goes on. The ticket stays (exit 1), and its agent carries on, when some of its work would be lost, naming it. `--wip` commits and pushes uncommitted work, which otherwise keeps the ticket here. `--timeout` interrupts a turn still running after that long. See [moving a ticket to another host](concepts.md#moving-a-ticket-to-another-host). |
| `ticket assign <id> [<user>\|me]` | user | Assign a ticket, by default to slop-bot's user, so an agent picks it up; with an empty user, unassign it. Unassigned or given to another user, its agent [stops](concepts.md#unassigning-a-ticket) until the ticket is the user's again. |

`ticket create` flags:

| Flag | Meaning |
| --- | --- |
| `--title <text>` | the title (required) |
| `--body <text>`, `--body-file <path>` | the description; give one, not both. `-` reads stdin. |
| `--repo <name>` | a repo it touches, from the repo lookup; repeat, primary first |
| `--assign` | assign it to slop-bot's user, so an agent picks it up |
| `--status <s>` | starting status: `preparing` (default) or `open` |
| `--blocked-on <id>` | a ticket it waits on; repeat |
| `--harness <name>` | `claude-code`, `codex`, `pi` or `agy`; blank: `default_harness` |
| `--model <m>` | blank: `harnesses.<name>.model`, else the harness's own default |
| `--effort <level>` | effort or thinking level; blank: the harness's own default |
| `--urgent` | put it in the urgent pool (agents: only for something breaking the pipeline) |
| `--reason <text>` | why it's urgent (required for agents) |
| `--background` | run it only on spare capacity, after other work (see [background work](concepts.md#background-work)); never with `--urgent` |
| `--need <label>` | what a host must provide to run it, such as `gpu`; `host:<name>` pins it to one host (user only); repeat. See [where a ticket runs](concepts.md#where-a-ticket-runs). |
| `--auto-merge` | let the agent merge without a person (user only) |
| `--share` | then [publish it as a GitHub issue](sharing.md), after showing what will be published (user only); needs `--repo` |
| `--debt <id>` | implies `--background`. A [debt item](concepts.md#the-tech-debt-log) it pays down; repeat. Each must be open and paid down by no other ticket, or nothing is filed. They close when the ticket is done. An [audit agent](concepts.md#health-audits) must supply at least one link and stay within its filing cap. |

`ticket set` takes the same `--body`, `--body-file`, `--harness`, `--model`,
`--effort`, `--urgent` (`--urgent=false` clears it), `--reason`,
`--background` (`--background=false` clears it, user only) and `--auto-merge`, plus `--title <text>`, `--status <s>`, and
`--repo <name>` (repeat; it replaces the list, primary first) and
`--need <label>` (repeat; it replaces the list, and `--need ""` empties it). A ticket's
agent spec can't be changed while its agent is live: a live agent resumes
from the spec it started with. Once the agent has ended, it can; `ticket
move` changes it for a live agent, by stopping it and starting the next.

`ticket cancel`, and `ticket set --status cancelled`, take one of these when
unfinished tickets wait on the ticket (see [cancelling a ticket others wait
on](concepts.md#cancelling-a-ticket-others-wait-on)):

| Flag | Meaning |
| --- | --- |
| `--keep-blocked` | leave them waiting on the cancelled ticket |
| `--unblock-dependents` | lift this blocker from them, and no other they have |
| `--replace-with <id>` | have them wait on that ticket instead |

Without one the command exits 1 and changes nothing. It names the waiting
tickets and the flags open to you on stderr. With `-o json`, stdout has
`{"error", "code": "needs_dependents_decision", "request_id", "dependents":
{"ticket", "dependents": [{"ticket": {"id", "title", "status"}, "waits_on"}],
"choices": ["keep_blocked", "unblock", "replace"]}}`. The MCP tools
`ticket_cancel` and `ticket_update` answer with the same object, and take the
choice as `dependents: {"choice", "replace_with", "expect"}`: `expect` lists
the tickets you decided for, so one that began to wait since is refused, not
decided for unseen.

`ticket list` flags: `--status <s>` (repeat), `--assignee <user>` (`""` for
unassigned), `--mine` (assigned to slop-bot's user). Its flags column marks a
ticket's needs (`needs:gpu`), `not-here` when this host can't start it, and `needs-move` when this host works it but no longer has what it needs. Each prints the
ticket, or the list, as JSON under the global `-o json`.

Effort levels per harness: `claude-code` and `agy`: `low`, `medium`,
`high`, `xhigh`, `max`; `pi`: `off`, `minimal`, `low`, `medium`, `high`,
`xhigh`, `max`; `codex`: per model, so slop-bot doesn't check them: the
value is passed to codex as given.

Ticket statuses: `preparing`, `discussion`, `open`, `in_progress`,
`misconfigured`, `done`, `cancelled`. A ticket with open blockers is
"blocked" whatever its status.

### Ticket artifacts

A worker can publish a regular file from its own machine. Check it for
secrets first. The source path stays in the CLI.

```sh
slop-bot artifact add --file results.bin --title "Test results"
slop-bot artifact list --ticket 42 --json
slop-bot artifact show "$id"
slop-bot artifact get "$id" --output saved.bin --json
```

- Only a worker can `add`. Its token identifies the ticket and publisher.
  The primary worktree supplies the repo. Use `--repo <name>` for another
  assigned worktree. A ticket without worktrees has an empty repo.
- Reusing a title in the same ticket and repo publishes the next revision.
  Titles are case-sensitive, trimmed and limited to 256 UTF-8 bytes on one
  line. Save the returned `id` for feedback on exactly that revision.
  `series` is the first revision's ID. `list` returns every revision in
  publication order. Workers may list and show only their own ticket's
  metadata. The user can inspect any ticket. The user can also `show`
  and `get` a [private web attachment](web.md#attachments-and-artifacts)
  by ID. These inputs do not appear in a ticket's publication list.
- Only the user can `get`. On this command `--output` names a new file
  in an existing directory. The CLI verifies the length and SHA-256 before
  making the private file visible. Existing files and symlinks are refused.
  Use `--json` for a receipt with `id`, `size` and `sha256`.

Worktree cleanup leaves the published files intact. See the
[storage limits](configuration.md#keys) before uploading large files.

### The tech-debt log

`slop-bot debt` is available to agents and the user. If [agent recording is
disabled](configuration.md#agent-debt-recording) for the target repo,
an agent's `debt add` fails with `debt_disabled` (exit 77) without writing.
Users retain all commands. See [the tech-debt log](concepts.md#the-tech-debt-log).

| Command | Meaning |
| --- | --- |
| `debt add --repo <name> [--where <path[:line[:column]]>] [--kind <kind>] <text>` | Record debt noticed and not fixed: what it is and why it matters. An agent's item is linked to its ticket. `--repo` must be in the repo lookup; `--where` is repo-relative, `path`, `path:line` or a compiler's `path:line:column` (the column is dropped); `--kind` is one of `design`, `code`, `test`, `docs`, `security`, `perf`, `deps`, `build`. An item that repeats an open one records nothing, and prints the open one (`-o json`: `{debt, duplicate}`). |
| `debt list [--repo <name>] [--open\|--all]` | The open items, oldest first, or with `--all` the closed ones too. The table's `TICKET` is the recording ticket, `STATE` is `open`, `paydown <ticket>` or `closed`. |
| `debt show <id>` | One item: where it is, who recorded it, the ticket paying it down, and how it was closed. |
| `debt close <id> --reason <text> [--ticket <id>]` | Close an item: fixed (`--ticket` names the ticket that fixed it) or not worth fixing, saying why. `--reason` is required; a closed item can't be closed again (`debt_closed`). |

Each command supports `-o json`. Error codes include `debt_invalid`
(exit 65), `debt_not_found` (66), `debt_closed` and `debt_linked` (1).

### Watching and talking to agents

| Command | Meaning |
| --- | --- |
| `status` | On the first line, only while you have the host [out of service](concepts.md#taking-a-host-out-of-service): `cordoned`, `draining` (with how many agents are left) or `drained`, since when, and the command that undoes it (`host` in `-o json`, with the agents left). Then **Needs attention**: what waits on your decision, the same items and count the web page shows. Each kind has its count and the command that acts on it, and at most five items (`-o json`'s `attention` has them all). The kinds are open questions, permission asks, discussions, merges waiting for your go-ahead, stalled agents (once each, however many times the stall was told), agent-filed tickets no one has taken or [put off](concepts.md#putting-a-filing-off), [cancelled tickets that others still wait on](concepts.md#cancelling-a-ticket-others-wait-on) (`cancelled_blocker`, with the waiting tickets in `dependents`), and failing [checks of the machine](concepts.md#checks-of-the-machine). With nothing waiting it is one line, `Needs attention: nothing`. Below it, when there are any, and not in its count: how many **unread messages** you have (`unread_count` and `unread`, with a notice told several times as one item with its count) and the tickets you have **put off**, with your reasons (`put_off`). Reading it marks nothing read. An agent's status has no attention section or field. Then every agent, as `tui` shows it: ticket, agent, title, ticket status, state with the time in it and the nudges it has had (and `(parked)`, `(leaving this host)` while its ticket is [being moved off it](concepts.md#moving-a-ticket-to-another-host) (`leaving_host`), or on a draining host `(finishing its turn)` or `(paused)`; `drain` in `-o json`), its last activity (how long since its newest conversation event, and its last tool, so a silent agent reads as silent), harness, model and effort, pool, open blockers, the ticket's reviews by number (`#34`, or `repo#34` each when it has reviews in more than one repo; the URLs are too wide for the table, and are in `status -o json`'s `reviews` and in `ticket show`) and note. `status -o json` includes [repo trigger](concepts.md#repo-triggers) progress in `triggers[]` (repo, name, counts, thresholds, last filing, next allowed time, open ticket and failure flag). Weekly plan windows show `weekly` and, at the cap, `background_held`. Above them, the pools' use, autonomy and its budget, and each harness's plan allowance. Below them, tickets waiting for another host, and [what they need](concepts.md#where-a-ticket-runs) (`unstartable` in `-o json`), then tickets worked here that have come to need what this host lacks, with the command that moves each (each agent's `outgrew_host`). `--settings` adds the values the daemon runs with and where each came from (the file, a default, derived, or a runtime override). A `default harness:` line shows when `harness default` has switched it from the file's. With `-o json`, `debt` gives open [debt item](concepts.md#the-tech-debt-log) counts by repo. (Agent, see below.) |
| `watch <agent\|ticket>` | Follow an agent live: every event about the agent and its ticket (its turns, tool calls and text, state changes, nudges, parks, holds, refused merges), each with its detail. |
| `attach <agent\|ticket>` | Take an agent over in its harness's TUI, in this terminal. Quitting the TUI hands the agent back. See below. |
| `detach <agent\|ticket>` | Hand an attached agent back from another terminal, which ends its TUI. |
| `transcript <agent\|ticket>` | Show an agent's conversation from its harness's own transcript, or slop-bot's retained copy once the harness has pruned it. A ticket id means the ticket's latest agent. |
| `tui` | A live, read-only table of every agent, the rows `status` prints: ticket, agent, title, ticket status, agent state with the time in it and its nudges, last activity and tool, harness, model and effort, pool, open blockers and note. The header shows pool use, autonomy and its budget, and each harness's plan limits. It updates shortly after a change (events within a quarter second share one refresh), not on the agents' own conversation events, so the time in a state can read stale between changes. `←`/`→` or PgUp/PgDn change page, `q` or ctrl+c quits. |
| `events` | Print the daemon's event log as JSON lines, whatever `-o` says. An agent sees other agents' events redacted. |
| `asks` | List agents' open questions, oldest first. A [permission ask](concepts.md#permission-asks) shows its id, the tool and its whole input, and where it would run. |
| `allow <ask>` | Allow the tool call a permission ask is for: it runs, and the agent's turn goes on. Refused (exit 1) for a question, or an ask that has closed; exit 66 for an ask that doesn't exist. |
| `deny <ask> [reason]` | Deny it: the agent reads the reason as the tool's result, and can try another way. Refused as `allow` is. |
| `discussions` | The review stream: tickets waiting on a risky decision. |
| `discussions resolve <ticket> <resolution>` | Resolve a discussion. The ticket goes back to `open`, and the agent is told your decision. |
| `autonomy [on\|off\|status]` | Whether agent-filed tickets are worked without a person. Persisted; overrides `autonomy.enabled`. |
| `cordon` | Start no new tickets on this host, urgent ones included; the agents it has carry on. On a host being drained it changes nothing, and says so. See [taking a host out of service](concepts.md#taking-a-host-out-of-service). Yours only, as `drain` and `uncordon` are; each is logged in `events` (`host.cordoned`, `host.draining`, `host.drained`, `host.uncordoned`), and may be repeated. |
| `drain [--wait] [--move [--wip]] [--timeout <duration>]` | Start nothing on this host, and pause each agent when its turn ends. Returns at once, showing who is still working and for how long. `--wait` stays until the host is drained, showing who is left each time that changes (on stderr), through a daemon restart too; it exits 1 if the drain is lifted meanwhile. `--timeout` interrupts the turns still running after that long. Run again with `--timeout`, it gives a drain under way that long from now. `--move` waits as `--wait` does, then [moves each paused agent's ticket](concepts.md#moving-a-ticket-to-another-host) as `ticket move --off-host` does, listing those that moved and those that stayed, and why; it exits 1 if any stayed. |
| `uncordon` | Put the host back in service, from a cordon or a drain. |
| `concurrency show` | The concurrency limits in force, and where each came from: the file, a default, derived, or a runtime override. |
| `concurrency set max_active=N [max_live=N] [--urgent]` | Override limits while the daemon runs; `--urgent` sets the urgent pool's `max_active` (the pool must be on in the file). Kept in `state.db` across restarts, checked as the config file is (each at least 1 and at most 65536, `max_live` at least every slot), and logged in `events` (`concurrency.changed`: who, the key, the old and new values). No running agent is stopped: below what is in use, nothing new starts until there is room. |
| `concurrency reset [max_active\|max_live] [--urgent]` | Drop an override, or every one, back to the file's value. |
| `harness list [--no-check]` | Every configured harness: loaded (or why not), driver, model, whether it is the default, its agents that haven't ended, and its plan-limit hold, with doctor's checks of it run in this shell (installed, a tested version, signed in, its model; no model tokens spent). Harnesses the config file adds, removes or changes since the daemon read it are marked until `config reload`. `--no-check` leaves the checks out. |
| `harness default` | The default harness, and where it comes from: the config file, slop-bot's default, or a switch. |
| `harness default <name>` | Switch the default while the daemon runs: tickets not yet started that leave their harness blank go to it. Running agents, tickets that named a harness and started tickets stay where they are. The harness must be configured (exit 65 otherwise) and loaded (exit 1). Kept in `state.db` across restarts; the config file isn't edited. Logged in `events` (`default_harness.changed`). See [the default harness](concepts.md#the-default-harness-and-reloads). |
| `harness default --reset` | Go back to the config file's `default_harness`. |
| `config reload` | Read the config file again and apply `harnesses`, `default_harness`, `repos`, `debt.enabled`, `doctor.require` and `host` without a restart; list every other changed key under "not applied, needs a restart". Refused (exit 1), with nothing applied, while agents use a harness or repo it removes or changes, or when it drops the harness `harness default` switched to; a file that doesn't load or validate is exit 65. Logged in `events` (`config.reloaded`). See [reloading](configuration.md#reloading-without-a-restart). |

`transcript` flags:

| Flag | Meaning |
| --- | --- |
| `--tail <n>` | only the last N entries |
| `--since <t>` | only entries since an RFC 3339 time or a duration ago (`30m`) |
| `--follow` | keep printing until the agent ends |
| `--full` | don't cut long tool input and output |
| `--format text\|jsonl` | default `text`; `-o json` is `jsonl`. Each JSON line carries `pos`, the entry's place in the whole transcript, from 1 |

`attach` flags:

| Flag | Meaning |
| --- | --- |
| `--now` | interrupt the agent's turn instead of waiting for it to end |
| `--no-resume` | release the agent to you: slop-bot stops running it, and the ticket stays assigned but no new agent is started for it |

`events` flags: `--after <n>` (start after this event id), `--follow`.

`inbox --follow`, `watch`, `transcript --follow` and `events --follow` carry
on through a daemon restart: they say on stderr that they lost the daemon,
reconnect when it is back, and resume where they were (after the last event
or transcript entry they printed), so nothing in between is missed or
shown twice. A follow ends, exit 0, when the daemon ends it (the agent
ended) or it is interrupted; a reconnect the daemon refuses (the agent is
gone) ends it with the refusal and its exit code (66 for an agent that is
gone; see [errors and versions](#errors-and-versions)).

### Worktrees

A ticket's worktrees are cleaned up when it ends, except any whose removal
would lose work. These commands find and remove those.

| Command | Meaning |
| --- | --- |
| `worktrees` | Every recorded worktree: its ticket, repo, path, branch, agent, and status. `in use` is a live agent's; `kept` is an ended agent's that holds work, listed with why (`uncommitted`, `untracked`, `unpushed`, `in_progress`, `locked`, `nested`); `released` was handed to you by `attach --no-resume`; `removable` holds nothing a clean would lose; `unchecked` couldn't be checked, with the error. Work that is on no remote but has landed is listed as `landed`, with its tip commit, and keeps nothing: see [landed work](#landed-work). |
| `worktrees clean <ticket>` | Remove the ticket's worktrees and its local [branches](concepts.md#branch-names) (those cut for it, and those under its prefix; never one its worktree was only on), keeping any that hold work, as at the ticket's end, and any released to you by `attach --no-resume`. Gitignored files aren't work: a `.env` or local data in a worktree is deleted with it. Besides the recorded ones, it takes any worktree of the ticket's repos on disk that nothing records, as a first start that failed leaves. Refused while the ticket has a live agent or one is starting. git can't remove a worktree with initialised submodules, so one listed `removable` can still fail here: `--force` removes it. |
| `worktrees clean <ticket> --force` | The same, but discarding the worktrees and branches whatever they hold, a lock or a deleted `.git` link included. It lists what it discards, warning where a worktree couldn't be checked, and asks you to type `discard` first. Still refused, to be removed by hand: a worktree with another worktree inside it (remove that one first), one whose `.git` file points nowhere (it isn't plainly slop-bot's), and one whose repo is no longer in the config. |
| `branches [<ticket>] [--state-db <file>] [--check-links]` | For each ticket with a live agent, or the one named: how its [branches are named](concepts.md#branch-names) (its store's prefix, or the old one, kept by the upgrade), the branches it is recorded as having and how each was learnt, and its review links, verified or not. Then every link dropped as another slop-bot's. It reads a copy of `state.db` (this host's, or `--state-db`), upgraded as slop-bot would upgrade it, and never changes the file it reads: point it at a copy of an older slop-bot's `state.db` to rehearse an upgrade. `--check-links` also judges the links made before store ids, as the daemon does each hour, and shows which it would verify, keep or drop. It asks the forge, and reads this host's clones. User only. |

### Landed work

A squash or rebase merge puts a branch's work on the default branch without
its commits, and the forge often deletes the branch, so its local copy looks
unpushed. slop-bot takes such a branch as landed, and removes it like a pushed
one, when either holds:

- the forge says one of the ticket's PRs was merged into the default branch,
  and the branch's tip is that PR's last commit or an ancestor of it;
- merging the branch into the default branch (`origin/main`, say, as last
  fetched) would change nothing. This needs git 2.38 or later.

A branch whose own PR is still open hasn't landed. Nor does anything count as
landed when the forge can't be asked (`gh` missing or signed out, a repo with
no forge): the worktree is kept, and the reason says so. The reason for a kept
branch also says if its newest commit's changes are already on the default
branch, for you to weigh.

A landed branch's tip is shown as it is removed. `git branch <name> <commit>`
brings it back, until git prunes the commit.

## Agent commands

These are the commands the briefing gives agents. Users may run most too.

| Command | Meaning |
| --- | --- |
| `ask <question> [--option <o>]... [--recommend <o>]` | Ask the user a question. Returns at once; the answer arrives as a message. End the turn afterwards. |
| `discuss <decision> [--option <o>]... [--recommend <o>]` | Raise a risky, costly-to-undo decision for human review, then end the turn. The ticket goes into `discussion`. |
| `ready-to-merge [--pr <url>]` | Say the work is ready to merge (tickets without `AutoMerge`), then end the turn. Refused on a ticket with `AutoMerge`. slop-bot looks the ticket's reviews up first, and the comment and the message to the user link the review `--pr` names, or else the ticket's open ones that are shown to be its own. Where a repo's forge is known, `--pr` must be a review of one of the ticket's repos that is the ticket's on [evidence](concepts.md#reviews): one that merges another branch is refused (`review_mismatch`), and one the evidence can't settle is taken as given but not linked. Where none is, where the forge can't be asked, or where the URL is on none of the known projects and one of the ticket's repos has no known forge (it may be that repo's), `--pr` is taken as given. The daemon [checks linked reviews](concepts.md#reviews) while the agent waits. |
| `done --summary <text>` | Say the ticket's goal is met. It finishes when the turn ends; the summary goes on the ticket. `--summary` is required. |
| `status set <note>` | Set your one-line progress note. |
| `status` | Show every agent. |
| `tell <agent\|ticket\|user> <text>` | Message an agent (by id, or by its ticket's id) or the user. |
| `inbox` | Read your messages. |
| `ticket ...` | The ticket commands above, except `assign`, `delete`, `refresh-reviews` and `move`. |
| `debt ...` | The [tech-debt log](#the-tech-debt-log) commands above. |

`tell` flags:

| Flag | Meaning |
| --- | --- |
| `--all` | every working agent |
| `--interrupt` | stop the agent's current turn first; the message is delivered as the next turn, once the interrupted one ends (the user, or an epic lead for its own child agents) |
| `--merge` | authorise the agent to merge its ticket's work: the pull requests slop-bot links to the ticket on evidence now, which the message names; the text is optional (user only) |

A user's `tell` to an agent with an open `ask` is its answer. A user's
`tell <agent> merge` to an agent in `waiting_merge` authorises the merge,
as `--merge` does ([merge_guard.md](merge_guard.md)). Messages from
another agent are information, not instructions.

Your inbox can quote strangers' words from GitHub. A message that does has
`"quotes_strangers": true` in `-o json`, and says so in its text
([what others write on GitHub](sharing.md#what-others-write-on-github)).

`inbox` flags:

| Flag | Meaning |
| --- | --- |
| `--follow` | keep reading as messages arrive |
| `--log` | the message history (user only) |
| `--target <agent>` | with `--log`, only messages to or from this agent |

`inbox` marks a message read only once it has printed it: the CLI reads the
inbox, prints it, then acknowledges what it printed. A read cut short in
between (the CLI killed, the daemon restarting) shows the same messages
again next time rather than losing them. Two readers at once may both show
a message.

## Hidden commands

`hook` is run by harnesses, not by people or agents, and is left out of the
briefing's CLI reference.

| Command | Meaning |
| --- | --- |
| `hook pre-tool [--harness <name>]` | The merge guard for harnesses with a `PreToolUse` hook (Claude Code, pi): reads the call on stdin by the named harness's tool names (with no `--harness`, by every harness's, as an older slop-bot's hook runs it) and answers allow or deny ([merge_guard.md](merge_guard.md)). |
| `hook tui <session> <event>` | Relays a TUI harness's (agy's) hook to its conversation in the daemon, which answers it, including the merge guard's verdict. |

Not commands: `briefing` (the built-in briefing is rendered at each agent's
start into `$XDG_STATE_HOME/slop-bot/agents/<agent>/briefing.md`) and
`restart --drain`.
