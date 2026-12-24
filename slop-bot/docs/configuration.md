# Configuration

slop-bot reads one YAML file, `slop-bot-config.yaml`. `slop-bot install`
writes a commented default where there is none, and never overwrites it.
`--config <path>` on any command points at another file. The file `install` writes sets only
`workspace_dir`, `briefing_path`, `default_harness`, `harnesses`, `repos` and
`doctor`, and lists `user`, `debt`, `concurrency`, `autonomy`, `agents` and
`log_level` as comments to uncomment, showing their defaults. Run `slop-bot doctor` after an edit, then
`slop-bot config reload` to apply what can change while the daemon runs (see
[reloading](#reloading-without-a-restart)); the rest needs a restart of the
service (`slop-bot service restart`).

The loader is strict:

- an unknown key is an error, so a misspelt setting can't silently not apply
- every problem is reported at once, each naming its field
- `~` expands to the home directory, and a relative path resolves against
  the config file's directory, not the daemon's working directory
- every key is optional, and a missing file at the default location means
  all defaults (an explicit `--config` that doesn't exist is an error)
- a key left out takes its default; a key written with `0` (or `0s`) means
  0. Where 0 turns something off, the table says what (`agents.stall_after:
  0s` turns stall detection off); where 0 can't work (`concurrency.max_active:
  0`) it is an error, never silently the default
- the daemon also checks, when it starts, that `briefing_path` is a file it
  can read, and refuses to start otherwise: no agent could start without it

`slop-bot doctor` prints the values that follow from others (`max_live`,
`retention.agents`, the autonomy budget) and what each `0` turns off, under
"settings"; `slop-bot status --settings` prints every value the running
daemon uses, and where it came from (the file, a default, derived, or a
runtime override). `slop-bot concurrency set` overrides `max_active`,
`urgent.max_active`, `lead`, `dev`, `review` and `max_live` without a restart; an override is kept in
`state.db`, checked as this file is, and leaves the file alone. The autonomy
budget stays on the file's slots. An override the file was since edited out
from under (it no longer validates) is ignored at start, with a warning, and
the file's values run until `concurrency reset` drops it.

`slop-bot harness default <name>` switches `default_harness` the same way,
kept in `state.db`, with the file left alone (see [the default
harness](concepts.md#the-default-harness-and-reloads)); `--reset` goes back to the
file's.

The two safe deletion settings, `ticketing.safe_linked_ticket_deletion` and
`ticketing.safe_github_backed_ticket_deletion`, and the team workflow
default, `workflow.enabled` (the default for new tickets the user files; an
agent's ticket follows the one it was filed from), have a switch each on the web
interface's Settings page (`/?view=settings`). A switch overrides the file the same
way, kept in `state.db`; the page shows which value is an override, and
puts it back to the file's on request. Only you change them: agents have
no way to. A repo's own team workflow default, `repos[].workflow.enabled`,
is set in the file only; the Settings page lists it (see [repository
defaults](team_workflow.md#repository-defaults)).

## Reloading without a restart

`slop-bot config reload` reads the file the daemon started on again and
applies these keys while it runs:

| Key | What a reload does |
| --- | --- |
| `default_harness` | Tickets not yet started that leave their harness blank go to the new one. A `harness default` switch stays over it. |
| `harnesses` | An added harness is loaded and can take tickets; a removed one is unloaded; a changed one (its driver, model, permissions, API key opt-in or threshold) is rebuilt. Agents already running keep the harness they started on. |
| `repos` | An added repo can be named by tickets; a removed or changed one is gone, or changed, for the worktrees made from now. |
| `repo_roots` | The directories scanned for repos; changes apply immediately (and a reload also discovers new repos under unchanged roots). |
| `debt.enabled` | The daemon checks the new default on the next agent add, even for running agents. |
| `doctor.require` | The next `doctor` checks the new list. |
| `host` | Tickets waiting for what the host now provides may start. One an agent already works stays with it. |
| `ticketing.safe_linked_ticket_deletion` | The next delete goes by the new value. A switch on the Settings page stays over it. |
| `ticketing.safe_github_backed_ticket_deletion` | The same. |
| `workflow.enabled` | New tickets the user files without an explicit in/out choice start in the team workflow (on) or outside it (off); an agent's ticket follows the ticket it was filed from. Existing tickets keep their workflow row and kind. A switch on the Settings page stays over it. A changed `repos[].workflow.enabled` applies the same way to new tickets with that repo as their primary repo (removing the key makes them inherit again); it isn't a change to the repo: agents working in it don't hold the reload up, and with `ticketing.system: github` it needs no restart. |
| `web.github_comment_authors` | The next comment read from GitHub goes by the new list. So does a change to `repos[].github_comment_authors`, which isn't a change to the repo: agents working in it don't hold the reload up, and with `ticketing.system: github` it needs no restart. |

A reload is refused, and nothing of it is applied, when it would:

- remove or change a harness that agents which haven't ended run on (their
  conversation lives in it): wait for them to end, then reload again
- remove or change a repo that agents, live or ended, have worktrees of:
  clean those up (`slop-bot worktrees clean <ticket>`) first
- drop the harness `slop-bot harness default` switched to: switch or reset
  it first
- not validate: the new file's keys are checked against the settings still
  running, as a file is checked whole

Every other key is left as it runs. The reload lists each one it finds
changed, with its running and new value, under "not applied, needs a
restart", and lists them again at every reload until the daemon restarts on
the file. `concurrency.*` among them can still be changed live with
`slop-bot concurrency set`. Each reload is logged in `events`
(`config.reloaded`), and `slop-bot harness list` marks the harnesses the file
adds, removes or changes until one runs.

Source checked against: `internal/config/config.go` and `effective.go`. The
key table is checked by `internal/config/docs_test.go`: it must list every
key the loader takes, and state the defaults the code applies.

## Keys

Durations are Go duration strings: `15m`, `24h`, `720h`.

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `workspace_dir` | path | `~/slop-bot/workspace` | Where ticket worktrees are created, as `t<ticket>-<repo>`. A ticket id is spelt as it is in lowercase letters and digits, any other character (uppercase too) as `_` and two hex digits: `PROJ-1` is `t_50_52_4f_4a_2d1-<repo>`. `uninstall` never deletes it. Must not be inside a repo's checkout. |
| `user` | string | the OS user name in local mode, the signed-in GitHub login in GitHub mode | Who slop-bot runs for. Tickets assigned to this id are its agents' to work. No spaces, and not `me`, which `ticket assign` uses to mean this user. |
| `briefing_path` | path | none | Your own briefing, appended to slop-bot's built-in one for every agent. Empty means none. See [concepts](concepts.md#the-briefing). `install` writes a stub at `~/.config/slop-bot/briefing.md` (in the config directory) and names it here. |
| `web.enabled` | bool | `false` | Start the [browser API](web.md) on TCP. No login unless `web.token` is set. Requires a restart. |
| `web.external_origin` | string | empty | One [HTTPS proxy origin](web.md#remote-access), with a loopback listener unless `web.allow_direct_access` is on. Requires a restart. |
| `web.allow_direct_access` | bool | `false` | Allow `web.external_origin` beside a `web.listen` outside loopback, for [both addresses at once](web.md#https-and-the-network-address-together). Whoever reaches the network address goes round the HTTPS gateway and any sign-in it does. Requires a restart. |
| `web.voice` | map of address to address | none | Where a browser that opened Console at that address finds [Slop Voice](web.md#voice). Both are written as the browser shows them, with no path. Without an entry for an address, Console offers no voice there. Requires a restart. |
| `web.listen` | string | `127.0.0.1:7842` | Literal IPv4 or bracketed IPv6 address and port. Anyone who can reach it has developer access. Requires a restart. |
| `host.name` | string | the hostname, lowercase, up to its first dot | This machine's name to tickets: one that needs `host:<name>` runs only here. Set it if the hostname can change. Give each machine sharing a queue its own. Lowercase letters, digits, `.`, `_` or `-`, a letter or digit first; at most 63 characters. See [where a ticket runs](concepts.md#where-a-ticket-runs). |
| `host.provides` | list of strings | empty | What this machine has that a ticket may need, such as `gpu`. Labels are spelt as `host.name` is; at most 15. |
| `log_level` | string | `info` | The daemon's log level: `debug`, `info`, `warn` or `error`. The `SLOP_BOT_LOG` environment variable, set to one of those, overrides it for one run of the daemon. |
| `default_harness` | string | `claude-code` | The harness a ticket with no `--harness` runs on. Must be listed under `harnesses`. `slop-bot harness default <name>` switches it while the daemon runs, without editing this file. |
| `agents_may_set_urgent` | bool | `true` | Whether an agent may file a ticket as urgent (with a required reason). The user always may. |
| `auto_merge_default` | bool | `false` | Default `AutoMerge` for new tickets the user files; their children inherit it. An explicit `--auto-merge=false` / `"auto_merge": false` still overrides it. This is per-installation config, not a global service default. |
| `ticketing.system` | string | `local` | Use local SQLite, [`github` for GitHub Issues](github_issues.md), or [`slop-tickets` for a server that several machines share](slop_tickets.md). |
| `ticketing.url` | string | none | The slop-tickets server: `http://<ip>:<port>` on this machine or over Tailscale, or `https://<name>`. Required for `slop-tickets`, refused for the others. |
| `ticketing.token_file` | path | `slop-tickets.token` beside the config file | The file with this machine's token for the server, which only you may read (`chmod 600`). The config names that file and never holds the token itself. Only for `slop-tickets`. |
| `ticketing.safe_linked_ticket_deletion` | bool | `true` | Refuse deleting a ticket other tickets wait on, naming them. `false` deletes it and unblocks them as removing the blocker would: each gets a comment and its `unblocked` event, so their agents are told. A ticket that holds nothing up (it is done, or every ticket that waits on it is done or cancelled) deletes either way; a cancelled blocker still holds its waiting tickets up. |
| `ticketing.safe_github_backed_ticket_deletion` | bool | `true` | Refuse deleting a ticket that is a GitHub issue's copy (`ticketing.system: github`): close the issue on GitHub instead. `false` deletes slop-bot's copy only. The issue stays on GitHub, and the next sync that sees it change there (or another issue name it as a dependency) imports it again, under the same id, with a fresh history. |
| `repo_roots` | list of paths | empty | Directories scanned at load/reload for immediate subdirectories that are git checkouts; each becomes a repo named after its directory unless that name/path is already in `repos`. Missing roots are skipped. |
| `repos[].name` | string | none | The repo's name in the lookup, and part of its worktree directory name. A letter or digit first, then letters, digits, `.`, `_` or `-`; no `..`; at most 100 characters; unique. |
| `repos[].path` | path | none | The repo's checkout on this machine. Required, and unique: two names for one checkout are refused. |
| `repos[].git_remote` | string | none | Accepted and kept, but nothing reads it yet (reserved for multi-machine use). |
| `repos[].forge` | string | blank: detected from the `origin` remote | Where the repo's reviews (pull requests) are: `github`, or `none` to never look them up. Blank detects `github` from an `origin` on github.com, and none otherwise. Set `github` for a GitHub Enterprise host. See [reviews](concepts.md#reviews). |
| `repos[].project` | string | blank: the `origin` remote's path | The repo's project on its forge (`owner/name`), when the `origin` remote's path isn't it. |
| `repos[].required_checks` | list of check names | empty | Check names that must pass before a review into the repo can merge, when its forge has no required-checks setting of its own. GitHub's branch protection and ruleset required status checks are combined where it has them; a 403 (a private repo on a free plan, or a token without admin rights) means no setting, so this list is used; with neither that setting nor this list, no checks are required. Names must not be empty or repeated. See [reviews](concepts.md#reviews). A reload applies a change even while agents work in the repo. |
| `repos[].watch_github` | bool | `false` | Put what other people do in the repo on GitHub in your inbox: issues they open, comments, pull requests they open, mark ready, merge or close, reviews, new commits, and who takes an issue. A reload turns it on or off, even while agents work in the repo. See [what others do on GitHub](sharing.md#what-others-do-on-github). Heard by [polling or a webhook](sharing.md#polling-or-a-webhook). |
| `debt.enabled` | bool | `true` | Allow agents to [record new debt](#agent-debt-recording) by default. |
| `repos[].workflow.enabled` | bool | unset: inherits `workflow.enabled` | The repo's own [team workflow default](team_workflow.md#repository-defaults) for new tickets the user files with it as their primary (first) repo: `true` on, `false` off, unset (the key left out) inherits `workflow.enabled`, including its Settings-page switch. A ticket's explicit choice, or a workflow kind or parent, wins over it; an agent's ticket follows the ticket it was filed from. Remove the key to inherit again. |
| `repos[].debt.enabled` | bool | inherits `debt.enabled` | Allow or refuse agent adds for this repo. |
| `repos[].github_comment_authors` | list of GitHub logins | unset: `web.github_comment_authors` | This repo's own list in place of `web.github_comment_authors`, for GitHub text on its `project`, which must then be set. `[]` passes nobody's words here. |
| `repos[].audit.max_paydown_tickets` | integer | `5` | Maximum new tickets per [health audit](concepts.md#health-audits). Zero means report only. Negative values are refused. |
| `repos[].triggers[].name` | string | none | Unique within this repo, with the same spelling rules as a repo name. Names the saved baseline. |
| `repos[].triggers[].when.merged_prs` | integer | 0 | Fire at this many merged PRs. Zero disables this threshold. |
| `repos[].triggers[].when.changed_lines` | integer | 0 | Fire at this many insertions plus deletions. Set at least one positive threshold. |
| `repos[].triggers[].when.min_gap` | duration | `0s` | Minimum time between filings. Use `168h` for a week. |
| `repos[].triggers[].ticket.title` | string | repo name followed by “repository health audit” | Required for custom tickets. |
| `repos[].triggers[].ticket.template` | string | none | Use `audit` for a health audit. Omit it for a plain-text custom ticket. |
| `repos[].triggers[].ticket.body_file` | path | none | Trusted file relative to the config file. With `template: audit` this [overrides the audit brief](#audit-overrides). Otherwise the text is used literally. With GitHub Issues the entire text is published in the repo's issue. |
| `repos[].triggers[].ticket.background` | boolean | `false` | Use [spare capacity](concepts.md#background-work). The audit template always runs in the background. |
| `concurrency.max_active` | int | `4` | Agents in a turn at once, in the normal pool; an attached agent holds a slot too, into its first turn after the hand-back (see [slots](concepts.md#slots)). At least 1. |
| `concurrency.max_live` | int | derived: the larger of `3 * max_active` and the slot total | Cap on live harness processes, working or waiting. At the cap, a start stops (parks) the longest-waiting idle agent, which is resumed when it next has work; see [slots](concepts.md#slots). Must be at least the slot total: `max_active + urgent.max_active`, plus the three role pools while `workflow.enabled`, or any repo's own `repos[].workflow.enabled`, is on. |
| `concurrency.urgent.max_active` | int | `1` | Agents in a turn at once, in the urgent pool. `0` turns the urgent pool off: urgent tickets then run in the normal pool, and `status` shows no urgent pool. |
| `concurrency.leads.max_active` | int | `4` | Agents in a turn at once in the team workflow lead pool (one lead per epic); used by tickets in the workflow, even when the new-ticket default is off. At least 1. |
| `concurrency.devs.max_active` | int | `4` | Agents in a turn at once in the team workflow dev pool; used by tickets in the workflow. At least 1. |
| `concurrency.reviewers.max_active` | int | `4` | Agents in a turn at once in the team workflow reviewer pool; used by tickets in the workflow. At least 1. |
| `concurrency.background.max_weekly_usage` | number | `80` | Percent of a harness's weekly allowance at which no [background work](concepts.md#background-work) starts or takes a turn on it. Above 0, up to 100. |
| `autonomy.enabled` | bool | `false` | Whether tickets that agents file are worked without a person. `slop-bot autonomy on\|off` overrides it at runtime and persists. |
| `autonomy.tickets_per_agent` | int | `10` | Budget of outstanding agent-filed tickets, per agent slot (`max_active + urgent.max_active`). At least 1. |
| `harnesses.<name>.driver` | string | the harness's only driver | One of the drivers below. |
| `harnesses.<name>.api_key_opt_in` | bool | `false` | Let the harness's API key variables through from the environment. Off, they are stripped: Claude Code in `-p` mode would otherwise bill an `ANTHROPIC_API_KEY` at API rates instead of using your subscription login. For `agy`, a non-empty `GEMINI_API_KEY` then makes its sessions run on the key (billed per token) instead of your Google sign-in. |
| `harnesses.<name>.permissive` | bool | `true` | Run the harness without permission prompts. Nobody watches a headless agent's dialogs. pi has no permission prompts, so `false` is refused for it. For Codex, `false` keeps its sandbox, and a request to leave it becomes a [permission ask](concepts.md#permission-asks); the merge guard then sees only those requests ([merge_guard.md](merge_guard.md)). |
| `harnesses.<name>.model` | string | blank | The model for agents whose ticket names none. Blank leaves it to the harness; pi's adapter then picks a known-good one and `doctor` warns. |
| `harnesses.<name>.limit_threshold` | number | `95` | Percent of the plan's allowance at which no new agent starts on this harness until the window resets. Above 0, up to 100. See [plan-limit holds](concepts.md#plan-limit-holds). |
| `agents.nudges` | int | `3` | How many times an agent that stops without a reason is nudged before it is stalled. `0` stalls it at its first such stop. |
| `agents.stall_after` | duration | `15m` | How long a working agent may go without an event before it is stalled. `0s` turns stall detection off. Not negative. |
| `agents.attach_lease` | duration | `30s` | How long an attach outlives its CLI's last heartbeat. Past it, the agent is handed back. Across a daemon restart, the attached CLI has this long to reconnect. At least 1s. See [attach](concepts.md#attach-and-hand-back). |
| `agents.move_grace` | duration | `5m` | How long a [move](concepts.md#moving-a-ticket-to-another-harness) lets the agent's turn under way end before it is cut off. Positive. |
| `agents.auto_move.after` | duration | none (off) | How long a harness must be held by its [plan limit](concepts.md#plan-limit-holds) before its agents are moved off it. Set with `agents.auto_move.to`. |
| `agents.auto_move.to` | list | none (off) | The configured harnesses an automatic move goes to, in order of preference: the first that can run the ticket and isn't held takes it. Background tickets also skip harnesses at their weekly background cap. Set with `agents.auto_move.after`. |
| `agents.ask_reminder_after` | duration | `24h` | How long an `ask` may go unanswered before you are reminded of it, once per ask, in your inbox. `0s` turns reminders off. Not negative. |
| `agents.env` | map[string]string | empty | Extra environment variables passed to every agent process, overriding the daemon environment (the per-agent `SLOP_BOT_AGENT_TOKEN` still wins). Useful when the dev wrapper isolates `XDG_CONFIG_HOME` and a tool such as `gh` needs the user’s config. |
| `retention.default` | duration | `2160h` (90 days) | Local retention window. Enable automatic linked cleanup in web Settings after previewing historical data. For all retention settings, `0s` means indefinite and negative values are invalid. See [linked retention](concepts.md#transcripts-and-retention). |
| `retention.transcripts` | duration | follows `retention.default` (`2160h`) | Legacy window for retained copies. Existing file deadlines are also respected. |
| `retention.events` | duration | follows `retention.default` (`2160h`) | Legacy event window. Applies directly to events without an agent or ticket, and to check-notice dedup claims (see [github_webhooks.md](github_webhooks.md)). |
| `retention.state_changes` | duration | follows `retention.default` (`2160h`) | Legacy agent history window. |
| `retention.messages` | duration | follows `retention.default` (`2160h`) | Legacy message window. Open questions and queued messages stay protected. |
| `retention.agents` | duration | longer of `retention.default` (`2160h`) and `retention.transcripts` | Legacy agent window. When both agent and transcript windows are explicit, the agent window must cover the transcript window. |
| `artifacts.max_bytes` | positive integer | `134217728` (128 MiB) | Maximum bytes in one upload. Restart to change. |
| `artifacts.total_bytes` | positive integer | `10737418240` (10 GiB) | Combined payload limit for published files, attachments and kanban images, including uploads in progress. At most 100,000 objects, including empty files. Lowering the limit preserves existing files. Restart to change. |
| `doctor.require` | list of strings | empty | Binaries your workflow needs on `PATH` (`gh`, linters). slop-bot doesn't use them, but its agents will; `doctor` fails when one is missing. Entries must not be blank. |
| `workflow.enabled` | bool | `false` | Default for new tickets the user files: `true` puts a new ticket the user files without an explicit in/out choice in the team workflow (lead/dev/reviewer hand-offs and stages), `false` keeps it out; an agent's ticket follows the ticket it was filed from. A ticket's explicit choice wins either way, and so does its primary repo's own `repos[].workflow.enabled`; existing tickets keep their row and kind, and a Settings-page switch overrides the file. |
| `workflow.lead_instructions` | string | blank: built-in | Extra instructions appended to the lead role's briefing. |
| `workflow.dev_instructions` | string | blank: built-in | Extra instructions appended to the dev role's briefing. |
| `workflow.review_instructions` | string | blank: built-in | Extra instructions appended to the reviewer role's briefing. |
| `workflow.roles.lead.harness` | string | blank: `default_harness` | Harness default for lead agents whose ticket names none. |
| `workflow.roles.lead.model` | string | blank: `harnesses.<harness>.model` | Model default for lead agents whose ticket names none. Set e.g. `openrouter/anthropic/claude-sonnet-5` to give the lead a stronger cloud model. |
| `workflow.roles.lead.effort` | string | blank: harness default | Effort default for lead agents whose ticket names none. |
| `workflow.roles.dev.harness` | string | blank: `default_harness` | Harness default for dev agents whose ticket names none. |
| `workflow.roles.dev.model` | string | blank: `harnesses.<harness>.model` | Model default for dev agents whose ticket names none. |
| `workflow.roles.dev.effort` | string | blank: harness default | Effort default for dev agents whose ticket names none. |
| `workflow.roles.review.harness` | string | blank: `default_harness` | Harness default for reviewer agents whose ticket names none. |
| `workflow.roles.review.model` | string | blank: `harnesses.<harness>.model` | Model default for reviewer agents whose ticket names none. |
| `workflow.roles.review.effort` | string | blank: harness default | Effort default for reviewer agents whose ticket names none. |
| `web.kanban` | bool | `true` | Serve the kanban page at `/kanban/` when `web.enabled` is on. `false` turns off the page and [the calls it makes](web.md#the-kanbans-calls). Requires a restart. |
| `web.ui_dir` | string | empty | Development only: a folder with a build of the kanban page, served instead of the one in the binary. The landing page offers it once it is built. Requires a restart. |
| `web.token` | string | empty (no auth) | Password for everything on the web listener except the GitHub webhook, which has its own signature. [How to use it](web.md#a-password). Empty means no login: whoever reaches the port has developer access. Requires a restart. |
| `web.github_webhook_secret` | string | empty (webhook off) | HMAC secret for GitHub's `X-Hub-Signature-256` webhook deliveries. Empty disables the webhook route. |
| `web.github_webhook_path` | string | `/hooks/github` | Path the optional HTTP server serves GitHub webhooks on. A tunnel or proxy for it must [forward this path and nothing else](github_webhooks.md#exposing-it). |
| `web.github_comment_authors` | list of GitHub logins | unset: GitHub's owners, members and collaborators | Whose words written on GitHub are passed to agents: [whose words reach agents](#whose-github-words-reach-agents). Unset, GitHub's `author_association` decides; set, only these logins, matched without regard to case, whatever GitHub calls them; `[]` passes nobody's. |
| `web.poll_interval` | duration | `2m` | Poll backstop interval for GitHub projects/events; `0s` turns polling off. |

If `harnesses` is empty, it holds just the default harness with all
defaults. A harness name can appear with no body (`codex:`) to take its
defaults.

### Harnesses and drivers

| Harness name | Drivers | Default |
| --- | --- | --- |
| `claude-code` | `stream-json` | `stream-json` |
| `codex` | `app-server` | `app-server` |
| `pi` | `rpc` | `rpc` |
| `agy` | `tui` | `tui` (needs tmux 3.4 or later) |

Any other harness name is an error.

## Annotated example

```yaml
# Where ticket worktrees are created. Never deleted by `uninstall`.
workspace_dir: ~/slop-bot/workspace

# Your own briefing, appended to slop-bot's. Read at each agent spawn, so
# an edit applies to the next agent without a restart.
briefing_path: ~/.config/slop-bot/briefing.md

default_harness: claude-code
agents_may_set_urgent: true

# The repo lookup: agents get a worktree of each repo their ticket names.
repos:
  - name: slop-factory
    path: ~/src/slop-factory
    audit: {max_paydown_tickets: 5}
    # Optional. Omit triggers to disable automatic filing.
    triggers:
      - name: audit
        when: {merged_prs: 15, changed_lines: 5000, min_gap: 168h}
        ticket: {template: audit, background: true}
  - name: tools
    path: ~/src/tools
    forge: github           # a GitHub Enterprise origin isn't detected
    project: platform/tools # its project, when origin's path isn't it
  - name: scratch
    path: ~/src/scratch
    forge: none             # never look its reviews up

# What this machine offers tickets that need it (`ticket create --need gpu`).
host:
  name: monopoly      # default: the hostname; pin a ticket with host:monopoly
  provides: [gpu]

concurrency:
  max_active: 4       # agents in a turn at once
  max_live: 12        # live harness processes, including waiting ones
  urgent:
    max_active: 1     # a separate pool, so urgent work never queues behind normal
  background:
    max_weekly_usage: 80  # background tickets stop at 80% of the weekly allowance

autonomy:
  enabled: false      # agent-filed tickets wait for you to assign them
  tickets_per_agent: 10   # budget = 10 * (4 + 1) = 50 outstanding tickets

harnesses:
  claude-code:
    driver: stream-json
    model: opus
    limit_threshold: 90   # hold new agents at 90% of the plan window
  codex: {}               # all defaults
  pi:
    model: "<provider>/<model>"   # a pair your pi login serves (`pi --list-models`)

agents:
  nudges: 3
  stall_after: 15m
  auto_move:            # move started tickets off a harness held this long
    after: 30m
    to: [codex, claude-code]

retention:
  default: 2160h

doctor:
  require: [gh]
```

## Whose GitHub words reach agents

Text written on GitHub reaches agents in webhook notices
([GitHub webhooks](github_webhooks.md#what-agents-are-told)) and in the
comments on a ticket that is a GitHub issue (`ticketing.system: github`).
One check decides whose words are passed on, wherever GitHub text comes in.
What others write in a watched repo goes to your inbox only, with everyone's
words; the same check marks there whose words agents wouldn't get
([what others write on GitHub](sharing.md#what-others-write-on-github)). Anyone else's comment reaches the agent only as a note that
someone wrote there, without their words, their login or a link.

```yaml
web:
  github_comment_authors: [your-login, a-colleague]
repos:
  - name: app
    path: ~/src/app
    project: owner/app
    github_comment_authors: [your-login, an-outside-reviewer]
  - name: quiet
    path: ~/src/quiet
    project: owner/quiet
    github_comment_authors: []   # nobody's words
```

- **Unset** (both keys left out): the words of the repository's owner,
  members and collaborators pass, going by GitHub's `author_association`.
- **Set:** only the logins listed, matched without regard to case, whatever
  GitHub calls them. A list can leave out a collaborator or let in someone
  outside the repository. A repo's own list replaces `web`'s for that repo.
  `[]` passes nobody's words.
- **A deleted account** shows on GitHub as `ghost`. Its words never pass,
  and `ghost` can't be listed: whoever wrote them can't be told apart.
- **A renamed account** is known by its new login only. A login someone gave
  up can be taken by someone else, whose words then pass: take a login off
  the list when its owner renames it.

**This decides what an agent may read, never what anyone may do.** A listed
person's words still reach the agent as an untrusted notice: they can't
answer a question, approve a merge or a decision, or start an agent. Agents
post on GitHub under your login, so words under your login may be an
agent's own: listing yourself doesn't make what is written there yours.

The Settings page of the console shows the list in force, for `web` and each
repo that has its own, and where it comes from. Only you change it: edit the
file and run `slop-bot config reload`.

## Agent debt recording

By default agents can add items to the [tech-debt log](concepts.md#the-tech-debt-log).
A repo inherits the global setting unless it sets its own `debt.enabled`.
Either value overrides the global one. For example, to allow agent adds
only in `app`, use the following settings.

```yaml
debt: {enabled: false}
repos:
  - name: app
    path: ~/src/app
    debt: {enabled: true}
  - name: tools
    path: ~/src/tools
```

To disable agent adds only in `app`, omit the global setting and put
`debt: {enabled: false}` under `app`. On a mixed ticket the built-in briefing
names only enabled repos for recording. With no repos on the ticket it
uses the enabled repos in the lookup.

Run `slop-bot config reload` after editing. Repo overrides follow the
[usual repo reload rules](#reloading-without-a-restart). Worktrees can
block a repo change, and GitHub ticketing requires a restart for repo
changes. After a successful reload the daemon checks every agent add
against the target repo, even if the agent has an older briefing.
New briefings and newly filed audits reflect the change. Existing ticket
text and your own briefing and templates are left intact.

You can always add, list, inspect and close items. Agents can still list,
inspect, close and link existing items. Ticket completion still settles
linked debt. Re-enabling adds needs no recovery. Audit triggers, reports,
paydown limits and autonomy keep their own settings.

## Audit overrides

To replace the standard brief for one repo, set its trigger's ticket to
`ticket: {template: audit, body_file: briefs/app.md}`. Keep the file in
your config directory. slop-bot checks the Go text template on startup
and config reload, then reads it again at filing. Include instructions
for gathering evidence, reporting gaps and ranking paydowns in your brief.
The trigger still adds the change range and counts and enforces the cap.

The template receives `{{.Repo}}`, the commit IDs `{{.Base}}` and `{{.Head}}`,
the previous filing time `{{.LastAudit}}` (test `{{if .LastAudit.IsZero}}`
for the first audit), the open item count `{{.OpenDebt}}`, whether agents can
record debt (`{{.DebtEnabled}}`) and the cap
`{{.MaxPaydownTickets}}`. For example, a monorepo can direct the agent to
run `services/app/health.sh` and review `git log {{.Base}}..{{.Head}}`.

## Where slop-bot keeps its files

`slop-bot paths` prints these, resolved for this shell. Each XDG variable is
honoured when set to an absolute path; otherwise the default applies. The
XDG spec says a relative value is invalid and must be ignored: slop-bot
ignores it, and `paths`, `doctor` and the daemon's log warn that it did.

| What | Default | Variable |
| --- | --- | --- |
| Config: `slop-bot-config.yaml`, `briefing.md` | `~/.config/slop-bot/` | `XDG_CONFIG_HOME` |
| Data: `tickets.db` (local tickets), `github.db` (GitHub projection), `conversations.db` (orchestrator history), `artifacts.db` and `objects/` (published files, attachments and kanban images), `daemon.lock` | `~/.local/share/slop-bot/` | `XDG_DATA_HOME` |
| State: `state.db`, `daemon.lock`, `agents/<id>/` (rendered briefings), `transcripts/`, `logs/` (macOS; under systemd the logs go to the journal, `journalctl --user -u slop-bot.service`) | `~/.local/state/slop-bot/` | `XDG_STATE_HOME` |
| Cache | `~/.cache/slop-bot/` | `XDG_CACHE_HOME` |
| Runtime: `slop-bot.sock`, `daemon.lock` | `$XDG_RUNTIME_DIR/slop-bot/` | `XDG_RUNTIME_DIR` |

The daemon holds a `daemon.lock` (an flock) in the runtime, state and data
directories, so two daemons can't share a socket or databases, even with
different runtime directories. The files stay when it stops; the kernel
drops the locks.

When `XDG_RUNTIME_DIR` is unset:

- Linux falls back to `/run/user/<uid>/slop-bot`, only if that directory is
  mode 0700 and yours
- macOS falls back to `$TMPDIR/slop-bot`

The socket path must be at most 103 bytes (macOS allows 104 including the
terminating NUL), so a long `XDG_RUNTIME_DIR` is refused with a message
saying so.

The installed service carries the paths and `PATH` resolved in the shell
that ran `install`. If you later change `XDG_*` variables or `PATH`, re-run
`slop-bot install`; `doctor` warns when the shell and the service disagree.
