# Concepts

Where this describes behaviour, it is checked against `internal/agents`,
`internal/state`, `internal/tickets`, the `ticketing` module,
`internal/daemon` and `internal/briefing`.

## Tickets and agents

A ticket has a status; an agent, one per ticket for the ticket's whole life,
has a state. They move together but are different things.

Ticket statuses:

| Status | Meaning |
| --- | --- |
| `preparing` | being refined: an agent reads the code, clarifies scope and chooses an approach. The start for every ticket unless filed straight into `open`. |
| `discussion` | waiting on a person to resolve a risky decision. Only the user may move a ticket out of it. |
| `open` | refined, ready to be worked once nothing blocks it |
| `in_progress` | being worked |
| `misconfigured` | parked until you fix it: its agent spec failed validation (an unconfigured harness, a bad effort), or its agent failed to start (or timed out starting 3 times in a row), or died or failed to resume too often (see below) |
| `done` | finished, only from `in_progress` |
| `cancelled` | dropped |

Being blocked is not a status: it is a ticket with open blockers. Blockers
gate the work, not the refinement, so a blocked `preparing` ticket still
gets an agent, and a blocked `open` one waits. A cancelled blocker still
blocks: see [cancelling a ticket others wait
on](#cancelling-a-ticket-others-wait-on).

A ticket gets an agent when it is `preparing` or `open`, assigned to the
configured `user`, not blocked (if `open`), has no live agent, and needs
nothing this host lacks. An agent whose ticket stops being assigned to the
user is [stopped](#unassigning-a-ticket) until it is again. Oldest first, those that need something ahead of
the rest.

## Where a ticket runs

A ticket can list what it needs of a host, and a host's config lists what it
[provides](configuration.md#keys). A host starts a ticket only when it
provides everything the ticket needs. One that needs nothing runs anywhere.

- A capability is a label you choose, such as `gpu`: `ticket create --need gpu`,
  and `host: {provides: [gpu]}` on the machines that have one.
- Every host also provides `host:<name>`, so `--need host:monopoly` pins a
  ticket to the host called monopoly.

A host with a GPU takes ordinary tickets too. Within urgent, normal and
background work alike, it starts tickets that need something before those that
need nothing.

A ticket this host can't start says why in `ticket show`, `status` and the
browser: "needs gpu; this host provides host:monopoly". The ticketing system
checks as well: a host says what it provides when it claims a ticket, and
the claim is refused if that isn't enough.

You can change what a ticket needs at any time (`ticket set --need`). An agent
already working it carries on here, through restarts and moves to another
harness, since its worktrees are on this host. The change counts the next time
the ticket is started afresh. Where hosts [share their tickets](slop_tickets.md),
`ticket set`, `ticket show` and `status` say so of a ticket worked on a host that
no longer has what it needs, and name the command that
[moves it](#moving-a-ticket-to-another-host). It is never moved by itself: a move
ends the agent's conversation and pushes its branches.

An agent may say which capabilities its own ticket, or one it filed that
hasn't started, needs. Only you can pin a ticket to a host or lift a pin. A
ticket an agent files inherits none of its parent's needs.

With tickets on [a slop-tickets server](slop_tickets.md), a host also leaves a
ticket whose repos or harness it doesn't have to one that does.

## Background work

Tickets filed with `ticket create --debt ID` start in the background.
Use `ticket create --background` or `ticket set ID --background` for other work.
Only the user can clear the flag with `--background=false`. A ticket cannot
be both urgent and background.

Background work shares the normal pool. Normal agents waiting for a slot
and eligible new normal tickets go first. At the weekly cap (80% by default)
on any weekly window of the chosen harness, background agents wait until a
lower report or a reset. A report without a reset expires after 30 minutes.
Before the first weekly report, the scheduler allows background work.
When normal work needs the slot or the weekly cap is reached, the daemon
asks a running background turn to stop at a safe point on harnesses that
can target just that turn (Codex and the TUI step hook). On Claude Code
and Pi, a late message could start another turn, so the daemon waits for
the current turn to end. The agent parks
between turns and resumes the same conversation with its inbox intact.
A background start never parks a normal agent to get a process.

## Repo triggers

[Configure a trigger](configuration.md#annotated-example) to file an open
ticket assigned to your user. No triggers are enabled by default. The daemon
checks on startup and hourly. Each repo and trigger name has its own saved
position in `state.db`. A new name starts at the current default branch tip
on `origin`, so enabling it ignores older history. Either threshold suffices
once the minimum gap has elapsed since filing. A ticket still open prevents
another filing until it is done or cancelled. Changes after filing count
toward the next ticket, even while the current one is open.

The sweep walks first parents. Merge commits and squash subjects ending in
`(#N)` count toward the PR threshold. Direct commits contribute only lines.
Each change counts its insertions and deletions against its first parent,
ignoring binary files. The sweep excludes background tickets and tickets
linked to open or closed debt, even after a change in priority. It matches
changes by the repo's recorded PR number or
the slop-bot ticket branch in a standard GitHub merge subject. A squash
without a recorded review cannot be attributed and counts as ordinary work.
If a sweep fails, check the daemon log. A rewritten default branch that
lost the baseline needs a new trigger name to start from the new tip.

## Health audits

An `audit` trigger asks a background agent to leave the code unchanged
and post a short report on the audit ticket. It runs go-quality's
`./health.sh`, reads the results, and checks the changes against the design,
repo conventions and open debt. If the script is missing or a collector
fails, the agent should explain the gaps and use the remaining evidence.

The agent checks open tickets and the debt log before ranking findings.
Each paydown has one aim, affected files, measurements where available,
the cost of leaving it and outer tests to protect behaviour. The agent
links existing debt items or records new ones first. When
[agent recording is disabled](configuration.md#agent-debt-recording),
the audit reports new findings and can file paydowns only for existing
items. A paydown must never lower coverage or mutation baselines.

The daemon enforces the [configured cap](configuration.md#keys) at filing.
It counts all tickets filed by the audit's agents, even after a restart
or cancellation of a paydown. Failed filings consume no places. The
ordinary outstanding ticket budget also applies. Audit paydowns wait for you
to assign them even with autonomy on. They run in the background once assigned.

## The agent lifecycle and states

A new agent gets its own worktrees, a rendered briefing and a token, and
starts in `starting`. It refines the ticket, works it, reviews and opens
PRs as your briefing says, merges only if the ticket has `AutoMerge`, and
declares the ticket done.

Agent states:

| State | Meaning |
| --- | --- |
| `starting` | the harness is launching |
| `refining` | in a turn, ticket `preparing` or in `discussion` |
| `working` | in a turn, ticket `open` or `in_progress` |
| `idle` | between turns: nudged, or interrupted by a person |
| `waiting_user` | has an open `ask`, or, mid-turn, its harness is waiting on a [permission ask](#permission-asks) |
| `discussion` | raised a `discuss` |
| `waiting_merge` | said `ready-to-merge` |
| `limit_wait` | the plan interrupted a turn. The agent waits for the [hold](#plan-limit-holds) and a free slot |
| `network_wait` | the harness couldn't reach its API, so the turn failed. slop-bot [tries it again](#when-the-network-drops) by itself |
| `stalled` | needs a person after too many nudges, another kind of turn failure, or silence mid-turn |
| `attached` | a person has taken over in the harness's TUI (see [attach](#attach-and-hand-back)) |
| `released` | handed to a person with `attach --no-resume`, or given up on (see below) |
| `done` | the ticket's goal is met |
| `exited` / `crashed` | the harness process ended, with status 0 / non-zero |

What an agent is waiting on is read from where it is recorded, not only
from this turn's declaration: open asks mean `waiting_user`, a ticket in
`discussion` means `discussion`. A permission ask is the exception: it
comes mid-turn, and the agent is `waiting_user` from the request until it
closes, then back to `refining` or `working` as the turn goes on.

If the harness process dies, the agent becomes `exited` or `crashed` and
the user is told. slop-bot then resumes it by its conversation id, up to 3
times in a row. The count resets only when a turn completes: a failed turn
doesn't reset it. Past 3, or when a resume fails, the agent is `released`
and its worktrees are cleaned up (any holding work are kept, and the user
is told; `slop-bot worktrees` lists them, and `worktrees clean` removes them). A `preparing` or `open` ticket is then parked as `misconfigured`,
so a new agent isn't started into the same failure. A harness that fails to
start is treated the same way: an `in_progress` ticket is stepped back to
`open` before being parked as `misconfigured`, so a refused start is not
retried forever. A start that only runs past the start timeout (2 minutes:
worktrees, harness and kick-off) is not: its claim is let go, so another
host may take the ticket, and this host tries again after a minute, then
two. The third timeout in a row on one host parks the ticket and tells you.
Each host keeps its own count in its `state.db`, so a restart keeps it; a
start that succeeds, or any change to the ticket (a requeue), starts it
again. `slop-bot ticket set <id> --status preparing`
puts a parked ticket back in line. A resume happens in the directory the
conversation started in, with any worktree gained since added.

Whenever a ticket's worktrees are cleaned up, at its end or when slop-bot
gives up on its agent as above, the ones holding work are kept
([`worktrees`](cli.md#worktrees) lists what counts). A squash-merged branch
doesn't count: slop-bot asks the forge, and git, whether its work
[landed](cli.md#landed-work). Gitignored files don't
count as work, so a `.env` or local data that the agent or you put in a
worktree is deleted with it: keep such files outside the worktree.

On a daemon restart, live agents' sessions outlive the daemon, and the next
daemon adopts each as it runs, with its token, mid-turn or between turns:
agy's (a TUI in tmux), and those of claude-code, codex and pi, which run in
tmux too ([hosted harness processes](#hosted-harness-processes)). One caught
mid-work is told that its slop-bot calls may have failed meanwhile. An agent
whose session can't be adopted is resumed by its conversation id instead,
and so is every agent of a harness run without tmux; parked agents (see
[slots](#slots)) wait for work. `slop-bot service stop` and `uninstall` end
the programmatic harnesses' sessions as the daemon stops (a turn under way
finishes first, as at any stop); `uninstall` ends agy's too. A ticket that is done or cancelled ends its agent, running or not,
at restart too. An agent the daemon stopped before it had a conversation is
released, and its ticket, not parked, gets a new agent.

### The agent machine

Each agent is one state machine (`internal/agents/agentfsm`, built on
[go-statechart](https://github.com/lowaa/go-statechart)), run by a
`chartactor` actor for as long as the agent lives in the daemon: across its
conversations, attaches and parks. Everything that happens to an agent is an event posted to its actor
(a harness event, a timer, a CLI call, a ticket change, the scheduler), taken
one at a time. The machine is pure: it decides, and what it decides comes
back as **effects** (do I/O, queue a notice, tell the user), which the daemon
runs. Most effects that can fail report back with an outcome event (a
hand-over, resume, finish, delivery); an owed write is held and retried instead
(see below).

Its diagram is checked in, generated from the definition:
[`agentfsm/testdata/agent.mmd`](../internal/agents/agentfsm/testdata/agent.mmd)
(Mermaid, which GitHub renders), with every transition, guard and effect in
words in
[`agent.txt`](../internal/agents/agentfsm/testdata/agent.txt). A test fails
when either is stale, so they are the machine as it is, and a change to the
machine shows in review as a change to them (see
[development](development.md#adding-a-state-or-event)).

It has three parallel regions:

| Region | What it is | Leaves |
| --- | --- | --- |
| **Activity** | what the agent is doing or waiting on. The only persisted one: its leaf is the state in the table above (`AwaitingPermission` is recorded as `waiting_user`, and restored as `WaitingUser`. A `LimitWait` or a `NetworkWait` is stored as `idle`, told apart in `agent_runs`). | `Starting`; `Refining`, `Working`, `AwaitingPermission`; `Idle`, `WaitingUser`, `Discussion`, `WaitingMerge`, `LimitWait`, `NetworkWait`, `Stalled`; `Attached`; `Exited`, `Crashed`; `Released`, `Done` |
| **Lifecycle** | an attach, a finish, a park, the daemon's stop or an end under way. Memory only. | `LifeLive`, `Attaching`, `Finishing`, `Parking`, `Parked`, `Stopping`; `EndUnderWay`, `Over` |
| **Turn** | the conversation's turn, and the fetch of the facts its end settles on. Memory only. | `NoTurn`, `Turning`, `Settling` |

Activity groups its leaves, so a rule is stated once for the group: `Live`
(everything running: `Busy` is `Refining`, `Working` and `AwaitingPermission`, a turn held up on a
[permission ask](#permission-asks), `Between` the seven
waiting states, of which `HarnessWait` is `LimitWait` and `NetworkWait`), `Dead` (`Exited`, `Crashed`) and `Ended` (`Released`,
`Done`). Lifecycle's `Ending` is `EndUnderWay` and `Over`: entering `Ended`
asks the owner for the end's work (`RunEnd`: the worktrees cleaned up, then
the end's records), and its `EndWorkDone` makes the agent `Over`, after which
its actor stops once its last writes land. What moves between them:

- **A turn begins** (`TurnStarted`): any live agent becomes `refining` or
  `working`, by the ticket's status. A person's turn in a joined session
  leaves it `attached`.
- **A turn ends** (`TurnEnded`): the Turn region enters `Settling`. A plan
  rejection or a lost network settles immediately, before the harness can
  exit. Other turns fetch the ticket and message facts first. A declared
  `done` takes priority, followed by a plan or network wait. Otherwise the agent handles pending messages, then
  open asks, a discussion, a declared merge, an interruption, a failed turn
  (`stalled`), blockers (`idle`), and last a nudge. That is the order of
  [declarations, nudges and stalls](#declarations-nudges-and-stalls).
  Attaching, parking, stopping and ending are quiet: the settle does nothing.
- **The harness exits** (`HarnessExited`): `exited` on status 0, `crashed`
  otherwise, then a recovery resumes it or gives it up. A dead agent stays
  `exited` or `crashed` until its resume lands (`Resumed` moves it to `idle`),
  so nothing is recorded as running before it is.
- **An attach** stops the programmatic conversation (a join stops nothing),
  takes the lease, and lands in `attached`. A hand-back of a joined session
  rejoins it, back in its turn or `idle`; of a hand-over, it resumes the
  conversation and lands in `starting`. Either finishes the ticket instead if
  `done` was declared. `attach --no-resume` ends in `released`.
- **A park** is Lifecycle `Parking`, then `Parked`. The Activity leaf stays as
  it was, so the waiting state it records is kept. A message, wake or new repo
  queues the agent for a slot, and the slot resumes it.
- **A pause**, for a host being [drained](#taking-a-host-out-of-service), is a
  park the scheduler asks of any agent between turns, whatever it waits on
  (`PauseChosen`), or, past the drain's timeout, of one mid-turn
  (`PauseCut`): the turn is interrupted, and the agent is told so when it is
  resumed. An agent isn't told the host drains, only asked to stop.
- **A stop** (the daemon stopping) overtakes any of those but an end, and an
  **end** (the ticket done or cancelled) overtakes everything.
- `starting` is entered only by a start or a hand-back, and an ended agent
  (`released`, `done`) never moves again: an event it can't take is ignored.

Every harness event carries the generation of the conversation it came from,
so a conversation since replaced is ignored, as is a resume's outcome when
none is outstanding.

#### What is recorded

A committed move is written to `state.db` by the machine's commit hook
(`internal/agents/agentstore`), in the same transaction as its history row and
its `agent.state` event, with what the agent declared (the declaration, its
summary, whether it holds a slot). So the event log says a move exactly when
`state.db` makes it, in the order the agent moved. Nothing else writes an
agent's state, a restart included. One that finds a record a stopped daemon
left half-moved (an attach's lease taken but the agent not yet `attached`, or a
hand-back's lease let go before its resume) restores the machine at the
recorded state, and the machine's first event (`Restored`) makes the move:
to `attached` ("attached at restart"), or on to `starting` ("an interrupted
hand-back"). An agent the daemon runs no machine for (its ticket ended while
the daemon was down, or its start failed or never got a conversation) is ended
the same way: its machine is restored and ended, and its own end cleans up and
records it. A step that leaves the state as `state.db` has it (a move back,
or a change to the context alone) logs no event.

A write that fails for a reason that may pass is logged, the move still made,
and the record (with its event) written again on the actor, with a backoff (1s,
doubling to 1m). It is the latest record that is written: moves made while the
write kept failing are one move in the history and the log, from what
`state.db` last held. One `state.db` refuses for good (the agent ended behind
it) is left as it is. At the daemon's stop, a record still owed is tried once
more, and logged if it fails again.

#### Owed writes

What the machine's effects write (a notice queued for the agent, the user
told, an event logged, a merge authorisation revoked, a lease let go, a park
marked) goes through the agent's **outbox**. One that fails is held, in order,
and tried again with the same backoff, behind any earlier one, so a parked mark
never lands before the record it follows. A notice queued late is then
delivered. One refused for good (the agent ended or went meanwhile) is
settled, as no retry would get through. An ended agent's actor stops only once
it is `Over` and every owed write has landed; at the daemon's stop, what is still held is tried
once more, and logged if it fails again. A blocker notice is the exception: its
record says whether the agent was told, so the next sync offers one that
failed again.

An effect that does I/O but answers for itself (a hand-over, a resume, a
finish, a delivery, a worktree sync) reports a failure as its own event, which
the machine decides on. A test classifies every effect as one or the other, or
as doing no I/O, so a new one can't go unhandled.

#### Leases are the machine's decision

The lease an attach holds is taken and let go by the machine's own steps: its
`HandOver` effect takes it, `ReleaseLease` lets it go, and a hand-over that
lands after the agent ended is let go as it arrives. The one lease taken
outside is a join's (it stops nothing, so there is no hand-over): the caller
takes it, and one helper settles it on every outcome of the call (answered,
withdrawn, abandoned, or dropped as the actor closed).

#### Facts are set only from committed steps

Code outside the machine (the manager, the scheduler, the CLI handlers) never
decides an agent's state, and never records a fact that depends on the machine
having taken an event when it only *posted* the event. The machine may drop an
event, or take it later. So a fact that depends on an event being taken is set
only from that event's committed step: by an effect the step emitted, or after
the step's status is published. Where the machine drops the event the fact
stays unset, and the owner offers the event again at its next sync or kick
(for the events the owner generates, such as a blockers or repos change; the
harness's own stale events are dropped for good).
Repeats are deduplicated where the fact is recorded (a blocker notice's
record, a sync's generation), never by a latch set ahead of the record. Others
read the status the actor publishes after each event, which may be one event
old, so whatever acts on one is checked again by the machine.

The slot scheduler (`pool`, the slot queue) stays outside the machine, a
single-goroutine loop over all agents. It only posts to an agent
(`SlotServed`, `ParkChosen`, `PauseChosen`, `PauseCut`, `StopBegun`, `End`), and an agent only asks it to
look again.

## Declarations, nudges and stalls

An agent must end each turn with a reason. These are the declarations, all
CLI commands:

| Declaration | Effect |
| --- | --- |
| `ask` | files a question for the user and returns at once; the agent carries on with what doesn't depend on the answer. When the turn ends, the agent is `waiting_user`. A user `tell` to an agent with open asks is the answer, mid-turn included. Broadcasts and slop-bot's own notices never answer. An ask still open `agents.ask_reminder_after` (default 24h) after it was asked brings you one reminder in your inbox; `0s` turns reminders off. |
| `discuss` | for a risky, costly-to-undo decision: moves the ticket to `discussion`, writes the options and recommendation as a ticket comment, tells the user. The agent is `discussion` at turn end. `discussions resolve <ticket> <text>` moves the ticket back to `open` and tells the agent. Leaving `discussion` is the user's alone: the agent can't move the ticket out (to any status, cancel included), and `done` is refused while it is there. |
| `ready-to-merge` | on a ticket without `AutoMerge`: comments (with the PR URL, if given), tells the user, and the agent is `waiting_merge`. Merge when the user tells the agent to. Refused if the ticket has `AutoMerge`. |
| `done --summary` | the ticket's goal is met, not merely merged: there may be checks or a deploy to verify first. The agent finishes when the turn ends; the summary goes on the ticket as a comment, the ticket becomes `done`, the transcript is kept, and worktrees are cleaned up. |

A declaration is acted on at the next turn end, so an agent's own CLI call
can land before the daemon sees the turn finish.

A turn that ends with none of these is **nudged**:
a message from slop-bot asks it to say why it stopped. After
`agents.nudges` nudges (default 3; 0 stalls it at the first), the next
such stop makes it `stalled` and tells the user. A turn that ended because a person interrupted it is
`idle`. A plan rejection waits without a nudge. Other failures stall the agent. A turn
that ends with none of the declarations on a ticket with open blockers
leaves the agent `idle`, not nudged: it was told to wait, and slop-bot wakes
it when they are done.

Separately, an agent that is in a turn but emits no event for
`agents.stall_after` (default 15 minutes) is `stalled`, and the user is told
how to `watch` it or `tell --interrupt` it. It returns to working when
events resume. `stall_after: 0s` turns this off. An agent waiting on a
permission ask is never stalled: its harness waits on you.

A turn that nothing was sent into and that shows nothing (no text, tool,
thinking or permission ask) for 2 minutes is taken for none: a harness
reported a turn start for something that wasn't one. The agent goes back
to what it was doing (`idle`, `waiting_merge` and so on), gives up its
slot, the move is logged as `empty turn dropped`, and anything sent to it
meanwhile is delivered. `tell --interrupt` to such an agent drops the turn
at once and delivers the message. A turn that has shown anything, or that
a message went into, is never dropped: once it has shown itself, only
`stall_after` watches it.

## Permission asks

Agents run permissive, but a harness may still ask whether one tool call
may run: Claude Code does for some commands its own checks want a person
for (a destructive one, or one its parser can't classify), and slop-bot
can't change those checks. slop-bot runs Claude Code with
`--permission-prompt-tool stdio`, so the request comes to the daemon as a
`can_use_tool` control request. In that order:

1. The [merge guard](merge_guard.md) screens it first. A merge it refuses
   is denied with the guard's reason, and you are never asked.
2. Otherwise it becomes a **permission ask** from the agent, which is
   `waiting_user` while its turn waits. `asks` and your inbox show the
   exact tool and its whole input (a shell tool's command as it would run,
   then the input as JSON), the working directory, and the harness's reason
   where it gives one.
3. You answer with `slop-bot allow <ask>` or `slop-bot deny <ask> [reason]`.
   The answer goes to the one request that ask was for, by the harness's
   request id: a repeated answer, or one to an ask that has closed, is
   refused and reaches nothing. A deny gives the agent your reason, so it
   can try another way. A plain `tell` doesn't answer a permission ask (it
   is steered into the waiting turn as usual), and nothing is ever allowed
   without you.
4. A request that closes unanswered closes its ask with a note saying why:
   the harness withdrew it (an interrupt does), the turn ended, the session
   stopped (an attach, a daemon stop that ends the session or an end deny it
   first, as a graceful stop would otherwise wait on it for ever), or the
   daemon restarted and the session couldn't be adopted (the request went
   with it: the agent is resumed and told its turn may have been cut
   short). A session adopted after a restart keeps its requests pending: the
   ask stays open, and its answer reaches the harness as before.

A permission ask is reminded of after `agents.ask_reminder_after`, like any
ask.

What the other harnesses do depends on `harnesses.<name>.permissive`:

- **Codex, permissive** (the default): never asks you. The daemon approves
  its commands once the merge guard has screened them.
- **Codex, not permissive**: runs in Codex's sandbox, and what the sandbox
  allows runs unasked. A request to go beyond it becomes a permission ask in
  the same way: a command to run outside the sandbox, a file change it
  doesn't allow, or more permissions. **A command you allow runs outside the
  sandbox, as you**, that once. More permissions hold for the rest of the
  turn, and the ask says so. A request for the whole session, or one
  slop-bot can't show you in full, is declined without asking, as are an MCP
  server's confirmations.
- **agy**: permissive, its hook answers `allow` and it never asks. Not
  permissive, agy asks at its own prompt, which only someone attached can
  answer: its hook can refuse a call but not grant one (agy 1.5.30), so
  slop-bot can't answer for you.

## Blockers

A ticket's blockers gate its work, not its refinement. While a ticket is
blocked, a live agent hears about it as a notice from slop-bot, not from the
user (so it carries no authority and answers no asks), each time the ticket
goes between blocked and unblocked, in any live status:

- blocked while `preparing`: carry on refining, don't start the work
- blocked later: stop at a safe point and end the turn
- unblocked: finish refining, or carry on with the work

What the agent was last told is kept in `state.db`, so the notice isn't
repeated. An agent that ends a turn with no declaration on a blocked ticket
waits: it is `idle`, not nudged. `done` is refused for a blocked ticket whose
work hasn't started. An agent may lift only blockers it added.

## Reviews

slop-bot keeps each ticket's review (pull request, merge request) per repo,
as it last found it on the repo's forge: its URL, number, state (`open`,
`merged` or `closed`) and branch. `status -o json` and `ticket show -o json`
carry them as `reviews`, so whatever reads them can link the review rather
than read an agent's note.

- **Which forge.** A repo's forge and project come from its `origin` remote:
  one on github.com is GitHub, spoken to through `gh` and its sign-in. A repo's
  config can name its forge (`forge: github` for a GitHub Enterprise host,
  `forge: none` to never look), and its project (`project: owner/name`) when
  origin's path isn't it ([configuration](configuration.md#keys)).
- **When.** The review is found by the branch checked out in each of the
  agent's worktrees (one of the [ticket's branches](#branch-names)), when the
  agent says `ready-to-merge` or `done`, and in the background when it sets
  its progress note (at most once a minute per ticket).
  `ticket refresh-reviews <id>` looks now. A status read never asks a forge.
- **While waiting for a merge.** Every five minutes the daemon checks the
  PR links from `ready-to-merge` for agents in `waiting_merge`, including
  parked agents. It checks each URL against the ticket's projects and
  branches. A manual refresh can't consume the notification. An unavailable
  forge is tried again on the next pass.
- **When a PR merges or closes.** The daemon queues a system message once
  for that watch. The agent resumes when its pool has a slot. It verifies
  what landed and checks any remaining PRs, CI or deployment work before
  declaring `done`. A closed PR might have been squash-merged locally or
  abandoned. The notice grants no merge permission. Dependants still wait
  for the ticket to finish.
- **Checks and required checks.** A review's check runs and commit statuses
  are read for its current head commit, every page; runs left from an
  earlier commit are ignored, and a run still in progress is ignored until
  it completes. The required checks come from the union of the repo's
  GitHub branch protection and ruleset required-checks settings where it has
  them; a 403 means no setting, otherwise `repos[].required_checks` applies,
  and with neither nothing is required. If the forge's required list can't be
  read, the runs are still returned with the required list marked unknown.
  See [configuration](configuration.md#keys).
- **Which review.** A branch's open review, or else its most recent. A
  branch with none (one just cut) leaves the repo's last review in place: a
  ticket that opens a second review in a repo shows it once it exists.
- **No forge.** A repo with no remote, an unknown host, `forge: none`, or a
  forge that can't be asked (`gh` missing, signed out, failing) has no
  review. That is logged in the daemon's log, and no agent verb fails for it.
- **`ready-to-merge --pr`** is checked where a forge is known: see
  [CLI](cli.md#agent-commands).
- **Only on evidence.** A review is linked to a ticket only on evidence that
  this store's ticket made it. A name alone isn't evidence: before store ids,
  two slop-bots' tickets of one number had the same branch names. The
  evidence is any one of:
  - the ticket's workflow row names the review;
  - its branch is under the ticket's store-named prefix;
  - its branch is one the ticket is recorded as having, or is under the
    ticket's old prefix, and its head is one of this clone's own commits on
    that branch. The head may be on the branch now, or in the branch's reflog
    (from before a rebase or an amend), and must be past the commit the
    branch was cut from. A branch that is another ticket's here (under its
    prefix, or cut for it) is never this ticket's evidence, even when one of
    this ticket's worktrees was on it.

  A review that merges a branch the ticket doesn't have is refused
  (`review_mismatch`). One the evidence can't settle isn't linked. Once
  proven, a link stays proven: after a merge commit takes its head onto the
  default branch, nothing could prove it again.
- **Links from before store ids.** The upgrade keeps them, unverified.
  Nothing acts on an unverified link: it joins no ticket's workflow, a
  submit for review doesn't take it, and it routes no GitHub event. A
  slop-bot from before this check reported every link it had to its
  ticket's workflow row, so a row may already name one. Such a PR, while
  its link is unverified or once it is dropped, isn't the ticket's on the
  row's word, and its merge or events move nothing. Every hour the daemon
  judges the unverified links of live tickets, by their branch and commits
  alone:
  - one shown to be its ticket's is verified;
  - one that merges none of its ticket's branches is dropped, with a comment
    on the ticket;
  - one that can't be told is kept, unverified, to be judged again.

  Nothing on the forge changes. [`slop-bot branches`](cli.md#worktrees)
  shows what is linked and what was dropped.

## Branch names

Each ticket's branches are named after the ticket store it is in:
`slop-bot/<store>/t<ticket>/<name>`. Two slop-bots sharing a remote, each with
its own store, so never share a branch name, even for tickets of one number.

- **The store id** belongs to the store, not the machine, and never changes.
  It is made when the store is, with no set-up, and holds no user or machine
  name, so it is safe to publish.
  - A local `tickets.db` makes one at random (`s` and ten hex digits).
  - A slop-tickets server reports its own.
  - GitHub Issues derives it from the issue repo's numeric id (`g` and ten
    hex digits), so two configs naming one repo agree.

  No id starts with `t`, so `slop-bot/<store>/` is never mistaken for an old
  name.
- **Old names.** Before store ids, branches were `slop-bot/t<ticket>/<name>`.
  A ticket this host worked before the upgrade keeps that prefix for good, so
  a live ticket carries on with its branch and PR. A ticket first worked
  after the upgrade takes its store's names. On an old-named branch the name
  alone proves nothing (see [Reviews](#reviews)).
- **Recorded branches.** slop-bot records each branch a ticket really has:
  - each one it cuts;
  - each one a worktree is on (also one the agent cut itself, under any
    name);
  - at the upgrade, those this host's worktrees were on.

  A worktree on no branch (mid-rebase or detached) keeps its record. Seeing
  a branch isn't owning it: an agent can switch to another ticket's branch.
  Clean-up deletes, and publishing commits to and pushes, only a ticket's own
  branches: those under its prefix and those slop-bot cut for it, each matched
  by its whole name. A worktree made again on a branch that exists records it
  as seen, not cut, unless it is under the ticket's prefix. A branch another
  ticket has as cut is never this ticket's, whatever its record says: it is
  kept, and the daemon's log says so. Work on any other branch is kept, never pushed. Hand-overs and
  review lookups use every recorded branch, and no forge is ever asked about
  an empty branch.
- **The remote** is never renamed or pruned by the upgrade. An old-named
  branch stays as it is until its ticket's work lands and clean-up deletes
  it, as before.

## The tech-debt log

Use `debt add` to record a problem you found but left for later. Include
the repo, what you noticed and why it matters. A path, line number and kind
are optional. The log in `state.db` keeps both open and closed items for
audits. It records the reporting agent's ticket automatically. Items added
by the user have no reporting ticket.

**Duplicates.** The log compares open items in the same repo at the same
path. It ignores line numbers because lines move. An item without a path
can match only another item without a path.

The comparison uses distinct lowercase words of at least three letters
or digits. Punctuation and whitespace separate words. Divide the number
of words the two items share by the number of distinct words across both
items (Jaccard similarity). A score of 0.6 or higher counts as a match.
If no words qualify, the texts must match apart from case. The command
returns the closest match unchanged, choosing the oldest on a tie. If the
debt comes back after closure, add it again to create a new item.

**Paying down debt.** Use `ticket create --debt <id>` for each item the
ticket will address. All items must be open and available before the
ticket can be filed. `ticket show` lists the linked items. When the agent
or user marks the ticket done, the scheduler closes them and records the
ticket as the fix. Cancelling the ticket frees the items for another
ticket. You can also close an item directly with `debt close <id> --reason
<text>`. Include `--ticket <id>` to credit a fix.

`status -o json` gives open counts by repo. Use `debt list` and `debt show`
for the underlying items.

## Messages

`tell` queues a message; `inbox` lists what an agent has. Delivery:

- mid-turn, steered into the running turn where the driver can do it
- otherwise at the next turn boundary, which needs a slot; an agent being
  woken for a message goes ahead of new tickets in its pool's queue
- held while a person is attached, and delivered at the hand-back

Each message says who sent it: the text is quoted with `> ` on every line
under a `[slop-bot] Message from ...` header line, the user's included, so
only slop-bot writes a header. slop-bot's own notices aren't quoted.
`tell --interrupt` delivers its message as the next turn, once the
interrupted one ends, not as a steer into it. A person may interrupt any
agent; an epic's lead may interrupt its own child agents.
A message from **user** carries the user's authority; one from another agent is information to weigh, not an
instruction. A loop guard stops ping-pong and flooding: at most 30
messages a minute from one sender, and 20 between one pair in ten minutes,
after which the user is told.

A notice to you that can repeat with nothing changed (an agent stalled again,
the same turn failure, ready to merge, needs a decision, a kept worktree, a
harness's warning) isn't sent again while the earlier one is unread. Once
anything but a nudge has been sent to the agent, or you have read the notice,
the next one is new.

A notice about something settled stops being unread by itself: a question or
its reminder once the question is closed, "needs a decision" once the ticket
has left discussion, and "ready to merge" once you have given the go-ahead or
the agent has moved on. It doesn't matter how you answered: from the CLI, the
web page or another host. The daemon looks when one of these changes and at
every sweep, so within half of `agents.attach_lease` (15 seconds by default).

## Slots

Two limits bound how many agents run. Both are counted per daemon.

- `concurrency.max_active` (default 4) counts agents **in a turn**. An
  agent waiting on an answer, a discussion or a merge holds no slot. One
  waiting on a [permission ask](#permission-asks) does: its turn is still
  running, so until you answer, it holds its slot like any busy agent. An
  agent a person is attached to holds one, and keeps it after the hand-back
  until its next turn, so new work can't take it in between: while a person
  is still in its TUI session, the messages it was handed back with wait
  for them to leave, and the slot waits too.
- `concurrency.urgent.max_active` (default 1) is a second, separate pool for
  urgent tickets, so a red main branch never queues behind normal work. `0`
  turns it off: urgent tickets then take normal slots.
- For tickets in the team workflow, `concurrency.leads.max_active`,
  `concurrency.devs.max_active` and `concurrency.reviewers.max_active` (default
  4 each) are separate pools and queues for the team workflow's lead, dev and
  reviewer agents. A lead never competes with dev or review slots; `slop-bot
  status` shows each as `lead`, `dev` and `review`. With the workflow off the
  role pools are unused and normal/urgent behaviour is unchanged.
- `concurrency.max_live` (default the larger of 3 times `max_active` and
  the slot total: `max_active` plus `urgent.max_active`, plus the three role
  pools while the workflow is on) caps live harness
  processes, working or waiting. At the cap, a start that needs a process
  stops the agent that has waited longest, between turns, on a person
  (`waiting_user`, `discussion`, `waiting_merge`, or `idle` after an
  interrupt) or on its ticket's blockers (`idle`). It is **parked**: it keeps
  its state, and its messages queue as usual. The first message for it, or a
  change to its ticket it must hear of (its blockers, a new repo), queues it
  for a slot, and it is resumed by its conversation id when it gets one,
  parking another if need be. A restart leaves a parked agent parked.
  `slop-bot status` shows it as `<state> (parked)` (`parked_at` in
  `--json`). A TUI session is never parked while a person is in it, or once
  joined, or adopted after a restart: stopping it would end their session.
  A programmatic session adopted after a restart is parked like any other. An
  agent in a turn, starting, attached, finishing, `stalled`, or with a
  message waiting for a slot is parked only for a parked agent ahead of it
  in the queue (it keeps its place). When no agent can be parked, the start
  waits.

`slop-bot concurrency set` changes these limits while the daemon runs (see
[the CLI](cli.md)). A new limit gates only new admissions: no running agent
is stopped or parked for it. Below what is in use, nothing new starts until
there is room: turns end under a lowered `max_active`, and under a lowered
`max_live` agents end, since a start still parks at most one agent, and so
waits while more are live than the limit. A pool with more agents in a turn
than its limit for 5 minutes is told to you once, as nothing new starts in
it until enough of them end; it is told again only after it has been back
within its limit. A restart resumes every agent that
was running, whatever the limit, as it does after the file is edited: they
are running agents, not new admissions. One that was in a turn keeps its slot
through the restart, so nothing new starts in it while the daemon takes the
agent's session back.

An agent that has an answer or message to act on is served before new
tickets, parked or not, first come first served per pool. New work never
jumps an agent already queued for a slot. The queue's order is kept in
`state.db`, so a restart serves it in the same order.

An urgent ticket is one the user marked `--urgent`, or an agent did, when
`agents_may_set_urgent` is true, with a required `--reason` that goes on the
ticket as a comment; the user isn't told separately. The briefing tells
agents to use it only for something breaking the pipeline.

## Unassigning a ticket

A ticket's agent works it only while the ticket is assigned to slop-bot's
`user`. Unassign it (`slop-bot ticket assign <id> ""`), or give it to someone
else, and its agent **stops**, whatever it is doing:

- In a turn, the turn is interrupted at once, not left to finish: what the
  agent did next could be work someone else now owns.
- Waiting (on you, a merge, a blocker, a plan limit), idle or
  [parked](#slots), it is parked where it is, and keeps what it waits on.
- Nothing starts it again. A message, comment, nudge, its blockers finishing,
  a plan reset or a daemon restart queues for it. Attaching to it is refused.
- It merges nothing. The [merge guard](merge_guard.md) refuses an agent's
  merge on a ticket not assigned to the user at the moment of the merge,
  `AutoMerge` or not, and a go-ahead you gave (`tell --merge`) is cleared.
- It isn't ended: its conversation, worktrees, branch and claim stay, as do
  the ticket's status and what was pushed. `ticket cancel` ends it.

`status` shows its state with `(stopped: unassigned)` or `(stopped: assigned
to ann)`, and `ticket show` names it. Assign the ticket back to the user
(`slop-bot ticket assign <id>`) and the agent carries on in its own
conversation, told it was stopped and to read the ticket for what changed
meanwhile.

It is the same with every [ticketing system](configuration.md#keys): the local
store, a [slop-tickets server](slop_tickets.md) and [GitHub
Issues](github_issues.md). Where hosts share tickets, the host that has the
agent stops it. With a slop-tickets server that can't be read when the daemon
starts, an agent resumes as it was, and is stopped once its ticket can be read;
the merge guard refuses its merges until then. With GitHub Issues the daemon
reads every live agent's issue before it resumes any, and doesn't start until
it can.

## Taking a host out of service

Before switching a host off, or to let it run dry, take it out of service.
Only you can; agents are refused. It is kept in `state.db`, so it lasts through
a daemon restart, a reboot and `upgrade-build`, until `slop-bot uncordon`.

- **`slop-bot cordon`**: no new ticket starts here, in either pool. The agents
  the host has carry on: they are nudged, messaged, and resumed after a crash
  or a restart. A ticket you [move](#moving-a-ticket-to-another-harness) gets
  its next agent, being work the host already had.
- **`slop-bot drain`**: no new ticket starts, and each agent is **paused** when
  its current turn ends. Its process stops; its conversation, worktrees, claim,
  and what it waits on are kept. Nothing starts it again: a message, nudge,
  blocker, plan reset or daemon restart queues for it, and is acted on after
  the uncordon. With no agent process left the host is **drained**, and safe to
  switch off.

What a drain does with an agent that isn't simply in a turn:

| The agent is | The drain |
| --- | --- |
| waiting (on you, a merge, a blocker, a plan limit, or stalled) | pauses it at once |
| starting | lets it run its first turn, then pauses it |
| asking [permission](#permission-asks) | waits: its turn is still running |
| attached to a person | waits for the hand-back, whatever the timeout, then pauses it |
| in a TUI session someone is typing in | asks again every couple of seconds until they have left |
| finishing (`done` declared), or its ticket cancelled | lets it end as normal |
| crashed | leaves it stopped: it is resumed after the uncordon |

`drain --timeout 10m` interrupts the turns still running after ten minutes.
Those agents are told their turn was cut short, and pick it up after the
uncordon. A message to an agent still in its last turn is held, not steered
into it, which would make it run on; `tell --interrupt` still interrupts it.
Attaching to a paused agent is refused.

`uncordon` puts the host back from either. Paused agents with something to do
take slots within the usual limits, ahead of new tickets. A `cordon` on a host
being drained leaves the drain in place. `slop-bot status`, `tui`, `health` and
the web page show the state first, while there is one.

The web page's [global chat](web.md#orchestrator-conversations) isn't an agent,
and a drain leaves it alone: let an answer you are waiting for finish before
switching off.

The tickets stay with this host while it is drained: another host doesn't pick
them up unless you [move them](#moving-a-ticket-to-another-host).

### Moving a ticket to another host

Where hosts [share their tickets](slop_tickets.md), one can let its tickets go
for the others to work: `slop-bot ticket move <id> --off-host` for one of them,
or `slop-bot drain --move` for all of them once the host is drained. Only you
can. You don't name the host: any that
[provides what the ticket needs](#where-a-ticket-runs) takes it. To choose, set
what it needs first: `slop-bot ticket set <id> --need gpu`, or
`--need host:<name>` for one host.

On a host in service, `--off-host` pauses that ticket's agent alone, by the
rules a drain has: a turn is left to end unless `--timeout` is given, and a
person attached is waited for. The host isn't cordoned, and its other agents
carry on. The daemon sees the move through, a restart included, so you can
interrupt the command. To call it off before the agent is paused, pin the ticket
here (`--need host:<this host>`): it then stays.

Then, in this order, so that a move cut short loses nothing:

1. The ticket's own [branches](#branch-names) are pushed from each of its
   worktrees, never forced.
2. A handover is posted on the ticket as a comment, for the next agent to read:
   the branches and how to check them out, the progress note, unanswered
   questions, messages the agent hadn't had, reviews, and a digest of its last
   steps.
3. The claim is released, and a ticket `in_progress` goes back to `open`.
4. The paused agent ends, and its worktrees here are removed. `uncordon` doesn't
   bring it back.

A host in service doesn't start a ticket it let go of again, even if it has all
the ticket needs. `status` lists it as waiting for another host until one takes
it. After that it is like any ticket, and may come back if that host lets it go.
To bring one back that nobody took, pin it here with `--need host:<this host>`;
you can lift the pin once it has started. A drained host starts its untaken
tickets again after `uncordon`.

The next agent starts a new conversation in new worktrees, and asks again what
still needs an answer. A ticket that was `in_progress` starts there at once if
there is room; another host may take five minutes to notice one that was
`preparing` or `open`.

The ticket **stays**, its agent carrying on unless the host is drained, and you
are told why, when:

- it has uncommitted or untracked files. `--wip` commits them to the ticket's
  branch and pushes that too. It is off by default, as what a public repo has
  been sent can't be taken back. Ignored files are never sent, and are lost
  with the worktree as they are when a ticket ends;
- a push is refused, or the repo's remote can't be reached or isn't set;
- a submodule has work that isn't on its own remote;
- commits are on a detached `HEAD` or a branch that isn't the ticket's, or a
  rebase or merge is under way;
- it is in `discussion`, in the team workflow, or pinned here (`host:<name>`);
- a message waiting for its agent has files.

A ticket this host holds without an agent (one parked, or between two
harnesses) isn't moved: requeue it here, or
[release its claim](slop_tickets.md#when-a-host-dies) once its work is pushed.

The GitHub issue of a [shared ticket](sharing.md#several-machines) is still kept up
to date by the host that shared it. Take it over from another before you retire
that one.

[Artifacts](cli.md#ticket-artifacts) aren't moved: they stay in this host's store, and
the handover says how many there are.

## The autonomous loop and its budget

By default, a ticket an agent files lands **unassigned**, in the review
stream for you to accept. With autonomy on (`autonomy.enabled`, or `slop-bot
autonomy on`), agent-filed tickets are assigned to you at once, so agents
pick them up: `preparing`, then the work.

- it applies to agent-filed tickets only; yours are always yours to assign
- an agent's ticket inherits `AutoMerge` from the ticket it was filed from;
  agents can't set it
- an agent filing with no repos inherits its creating ticket's repos
- the budget caps **outstanding** agent-filed tickets (not finished ones) at
  `autonomy.tickets_per_agent` times the number of slots, normal plus urgent
  in the config file (default 10 x 5 = 50; a `concurrency set` override
  doesn't change it). Past it, filings are refused, and the user is told
  once when it fills.
- the `autonomy` runtime toggle is stored in `state.db` and wins over the
  config default

## Attach and hand-back

A harness gets one of two attaches, by its driver.

- **Join** (TUI harnesses: agy). `attach` runs `tmux attach` on the agent's
  own session, which runs on: nothing stops, and nothing is typed under you.
  Messages are held while you're in it (retried every 2s), your turns leave
  the agent `attached`, declarations wait for the hand-back, and detaching
  (`Ctrl-b d`, or `slop-bot detach`) hands it back with the held messages.
  `--now` interrupts the agent's turn first. Quitting agy ends the session,
  and the hand-back resumes the conversation. `--no-resume` is refused.
- **Hand-over** (programmatic harnesses: Claude Code, Codex, pi), below.

The rest of this section is the hand-over, except where it says otherwise.

`slop-bot attach <agent|ticket>` lets a person take over an agent's session.
It stops the programmatic session at the end of the agent's turn (with
`--now`, it interrupts the turn instead of waiting), then runs the harness's
own TUI, resuming the same conversation, in your terminal. The TUI gets a
fresh agent token, so `ask` and `done` work from inside it.

- one attach per agent. A second is told who holds it.
- a parked agent (see [slots](#slots)) has no session to take over:
  `attach` queues it to be resumed, without a message (a `tell` to an
  agent with open asks would answer them), and asks you to attach again in a
  moment.
- the attach holds a **lease**, renewed by the CLI's heartbeat (a third of
  the lease apart), for both kinds. If the heartbeat stops for
  `agents.attach_lease` (default 30s), the agent is handed back without the
  CLI. After a daemon restart the CLI has that long to reconnect. Other
  renewal errors, such as a busy database, are logged and retried, never a
  reason to end the attach.
- while attached, messages are held, not typed into the session, and are
  delivered at the hand-back with a note that a person worked with the agent
- the agent is handed back, and resumed by its conversation id, when you
  quit the TUI, when the terminal hangs up, when the lease expires, or when
  `slop-bot detach <agent|ticket>` is run from another terminal (which ends
  the TUI)
- if the agent ran `done` from inside the TUI, the hand-back finishes the
  ticket instead of resuming the agent. If the ticket was cancelled during
  the attach, the agent just ends.
- `--no-resume` releases the agent to you: it is `released`, nothing
  resumes it, and the ticket stays assigned, but no new agent is
  started for it. The merge guard still applies in the TUI, except Codex's,
  which runs with approvals bypassed ([merge_guard.md](merge_guard.md)).

A hand-back is a start: it takes the ticket's start place before it lets
go of the lease, waits for a start already in flight for the ticket, and
its resume is bounded by the start timeout (2 minutes). A ticket cancelled
mid hand-back ends the agent instead. A hand-back that reaches a daemon
already stopping is refused (503) and the attach keeps its lease: the
attached CLI retries it against the next daemon, or the lease's expiry
hands it back there. A daemon that stops during a hand-back's resume
leaves the agent for its next start to resume.

## Transcripts and retention

`slop-bot transcript <agent|ticket>` reads an agent's conversation from the
harness's own session files (Claude Code's JSONL under
`$CLAUDE_CONFIG_DIR/projects`, Codex's rollout, pi's session JSONL) and
normalises it. When an agent ends, slop-bot copies the normalised
transcript to `$XDG_STATE_HOME/slop-bot/transcripts/`, because harnesses
prune their own. A later read prefers the harness's copy (it may have more,
for example after an attach) and falls back to the retained one.

Run `slop-bot retention preview` to see which tickets and conversations
would expire, what each contains and why others stay. Use `--json` for
scripts. It reads the config file and opens the state and ticket databases
in read-only mode, even with the daemon stopped. It also reads the
conversation and media databases when present. Missing databases or an
incompatible schema can make the preview fail. It never runs migrations,
contacts a forge, opens transcript files or changes external issues.
Harness providers control their own copies.

### Upgrading

The default is now `retention.default: 2160h` (90 days). The old defaults
were 30 days for most records and at least 90 days for agents. No config
is rewritten. Explicit legacy settings survive, including an agent window
that covered the old implicit transcript default. For linked work the
longest of the default and the five legacy windows wins. Any zero keeps
the entire group indefinitely. A stored transcript deadline can extend
that window. Previously removed data cannot be restored.

A purge by a version from before `state.db` migration 45 left some of a
ticket's rows in `state.db`: its branches, reviewers' records, workflow
sessions and journal, dropped reviews, timed-out starts, and the title and
body it was shared as an issue with. Later purges delete these. Upgrading
does not clear what earlier ones left. To see whether anything was ever
purged, count the retired tickets:

```sh
sqlite3 ~/.local/state/slop-bot/state.db "SELECT count(*) FROM retired_tickets"
```

If it is 0, nothing was left behind. Otherwise you can delete the rows by
hand. `slop-bot paths` shows where your `state.db` is. Stop the service, copy
the file somewhere safe, then run this on it with `sqlite3` and start the
service again:

```sql
BEGIN;
DELETE FROM dropped_reviews WHERE ticket_id IN retired_tickets;
DELETE FROM issue_shares WHERE ticket_id IN retired_tickets;
DELETE FROM review_bases
  WHERE ticket_id IN retired_tickets OR agent_id IN retired_agents;
DELETE FROM start_timeouts WHERE ticket_id IN retired_tickets;
DELETE FROM ticket_branch_names WHERE ticket_id IN retired_tickets;
DELETE FROM ticket_branches WHERE ticket_id IN retired_tickets;
DELETE FROM workflow_journal WHERE ticket_id IN retired_tickets;
DELETE FROM workflow_sessions
  WHERE ticket_id IN retired_tickets OR agent_id IN retired_agents;
DELETE FROM workflow_tickets WHERE ticket_id IN retired_tickets;
COMMIT;
```

`retired_tickets` has the retired tickets of the store in use when slop-bot
last started. On a host that purged tickets of its own and has since joined a
[ticket server](slop_tickets.md) it is empty: the server's tickets may share
their numbers, and none of them is retired.

To consolidate overrides, set `retention.default` to the longest desired
window (use `0s` to keep everything), then remove the individual keys.
An explicit `retention.events` still controls unlinked events independently.
Preview before restarting the daemon to apply the new settings.

### What stays together

- A local ticket, comments, ticket feed, agents and state history,
  messages, questions, decisions, reviews, branch records, workflow records,
  events and transcript copies
  share a window starting at completion or cancellation. The database
  records the last ticket field update, so a later edit can extend this
  deadline. Reopening stops the clock. Closing again starts a full window.
  Eligibility begins at the deadline.
- Active and blocked work, live, finishing or handed-over agents, pending moves,
  recorded worktrees, queued work or messages, unanswered questions and
  workflow changes still to be finished stay protected. So do tickets referenced by the debt log. Retained
  tickets keep their blockers, parents, attribution links and the tickets of
  any other agents that worked on or reviewed them. Messages
  between tickets count on both sides and keep both histories together.
- Ticket conversations share their ticket's window. A pinned or live
  conversation holds the entire ticket. Global and repository conversations
  appear separately under `standalone` in JSON. Their window runs from
  creation or the last new message, whichever is later, using
  `retention.default`. Pins and live sessions protect these too. Archiving
  changes visibility only. The preview omits titles, message text, settings
  and native session IDs.
- Missing tickets and unresolved links stay protected. External ticket
  projections stay local and are excluded from expiry. A pending decision,
  a trigger cursor or a ticket feed entry the scheduler has yet to process
  can also delay removal. The offline CLI preview omits the scheduler check.
- A published revision belongs to its ticket. A retained chat or worker
  message referencing that revision holds its ticket. Private uploads
  use the default window from upload time and stay while any message
  references them. Purging a single owner also selects its private uploads
  if nothing else needs them. Review these files in the preview.
- Events with neither a ticket nor an agent continue to expire independently.
  The hourly sweep removes those strictly older than their event window.

### Preview and cleanup

In **Settings → Local data retention**, choose **Configured expiry** and
**Preview retention**. The preview lists existing history, expiry dates,
record counts and reasons for keeping records. The new linked sweep is
off until you review this preview and explicitly enable automatic cleanup.
It then runs hourly, including after a daemon restart or disabling the
web listener. A different data directory, backend or effective retention
window requires matching approval. Use the same preview to pause cleanup.

To delete once, preview configured expiry, a ticket ID, a conversation ID
or a minimum age in whole 24-hour days. A conversation selection removes
just that chat and any eligible private uploads. A ticket selection includes
its chats. Age uses the same clocks as expiry and also covers unlinked
events. Review the selected records across all pages, then confirm.
Deleting before a finite deadline requires a separate acknowledgement.
You cannot override a pin, an indefinite window or another protection.
Cancel makes no change. If the selection changes, preview again.

Deletion removes Slop-bot's local records and retained file copies. It
does not erase provider sessions, forge issues, repository files, live
worktrees or independent backups. This is logical deletion, with no
guarantee of secure erasure. A ticket [shared as an issue](sharing.md) keeps
a record without its text until slop-bot has said on the issue that it is no
longer updated, which waits for GitHub to answer. Minimal identifiers remain to reject stale
writes and duplicate requests. Restoring a backup can restore old history.

### Integration contract

The daemon recomputes the reference graph under immediate SQLite writer
locks in media, ticket, conversation and state order. Each database has a
separate WAL. State commits first with the exact pending targets. Recovery
resumes the remaining commits before serving requests. Conversation and
ticket changes are checked before replay. The media commit retires the
object after message removal. File cleanup retries missing files safely,
and quota is released after removal. The pending record is cleared last.
Retired IDs prevent delayed callbacks and uploads from recreating links.
The ticket feed checks its durable sequence even when its last row is gone.
State event readers use the prune watermark to detect gaps.

## Plan-limit holds

Harnesses report how much of the user's plan allowance is used, per window
(for example a five-hour and a weekly window). slop-bot keeps the latest
report of each, saved across restarts, and `slop-bot status` shows them.

When any window of a harness reaches `harnesses.<name>.limit_threshold`
(default 95%), **no new agent starts** on that harness until the last of
those windows resets. When a harness reports no reset time, the hold lasts
30 minutes. Agents already running are untouched, so they can finish. The
user is told once per hold, and an event is logged per held ticket.

A Codex or Claude Code turn that fails at a usage or rate limit puts
the harness on hold too. The agent keeps its conversation and queue
position across daemon restarts. `status` shows the last reset it needs,
using the 30-minute deadline when the harness gave no time. Messages
wait in its inbox. Agents on other harnesses can use the available slots.

When the last hold clears, waiting agents resume oldest first within
their pool’s `max_active`. Each gets a short continuation note and any
queued messages. A context-window failure still stalls the agent. Waiting
for a plan reset cannot free conversation space.

A held ticket that left its harness, model and effort blank, and was never
started, goes to another configured harness that isn't held. Any other
ticket waits: it named its harness, or its conversation lives in one. To
send new work elsewhere for good, rather than ticket by ticket, switch the
default (see [the default harness](#the-default-harness-and-reloads)).

`slop-bot ticket move` takes a started one to another harness by hand, and
`agents.auto_move` does it for you after a hold has lasted long enough: see
[moving a ticket](#moving-a-ticket-to-another-harness).

## When the network drops

A turn that failed only because the harness couldn't reach its API is tried
again by slop-bot itself. That is a DNS failure, a connection refused, reset
or cut off, a timeout, or the API answering that it is down or overloaded (a
5xx). The agent is told its turn was cut off, and to carry on.

- The first retry comes within 30 seconds. Each failure in a row doubles the
  wait, up to 10 minutes, for as long as the outage lasts. Every wait is
  shortened by a random part of up to half, so agents that failed together
  don't all come back at once. A tool call, or a turn that ends any other
  way, starts the count afresh.
- Meanwhile the agent is in `network_wait`. It holds no slot, its messages
  wait in its inbox, and it isn't stalled. `slop-bot status` says "waiting for
  the network, next try in 2m" (`network_since` and `next_try_at` in
  `-o json`). The wait survives a daemon restart, or the harness exiting.
- Codex doesn't end its turn when it can't connect at all: it keeps trying,
  at most a minute apart. The agent stays in its turn, with its slot, and
  `status` says "waiting for the network, trying now".
- After an hour the user is told once for the host, not once per agent.

A lost login, a refused request, a certificate that isn't trusted, a usage
limit, or a failure slop-bot can't place is not retried: the agent stalls, or
[waits for its plan](#plan-limit-holds). `pi` and `agy` don't say what kind of
failure ended a turn, so theirs stall too.

## Moving a ticket to another harness

Only the user can run `slop-bot ticket move <id> --harness <name>`.
For example, `slop-bot ticket move 42 --harness codex --effort high`
starts a fresh conversation on Codex. Omit `--model` or `--effort` to
use the target harness's defaults.

1. The daemon records the new settings and asks the current agent to
   stop. Between turns it stops immediately. If the harness can receive
   messages mid-turn, slop-bot first asks the agent to commit its work
   in progress to its branch without pushing. The turn has
   `agents.move_grace` (5 minutes by default) to finish before slop-bot
   forces a stop.
2. The scheduler uses the ticket's usual priority and slot limits to
   start the successor in the same worktrees, on the same branches.
   Uncommitted changes stay in place. The new harness gets its usual
   briefing, permissions and merge guard.
3. The first prompt includes the ticket, comments, pending discussion,
   last progress note, recorded reviews, and each worktree's branch,
   commits ahead of the default branch and uncommitted changes. A short
   digest of recent assistant messages and tool calls comes directly
   from the transcript without spending more plan allowance. Queued
   messages travel with the handover. Unanswered questions reopen under
   the successor with new ask IDs. Permission requests expire with the
   old session.

`ticket show` lists the ticket's agents in order, including each harness
and where it moved. `status` shows the live agent's harness. Moves require
a live agent. For a ticket without one, use `ticket set --harness`.
A move is refused during startup, resume, attach or finish, for an
unavailable or held target, and when the resolved harness, model and
effort would stay the same.

**Automatic moves** are off by default. Set `agents.auto_move.after` and
`agents.auto_move.to` to move agents after a continuous plan-limit hold.
The first configured, available fallback in the list that isn't held
wins. A running turn can finish first. Attached and finishing agents
stay put. The user receives a message for each automatic move. If the
hold clears first, normal plan-limit recovery applies.

A move preserves [background priority](#background-work). A weekly
background cap alone does not trigger a move. For background tickets,
manual moves refuse a target at its weekly cap and automatic moves skip
it. The successor still waits for spare capacity behind normal work.

A daemon restart restores holds and starts the automatic delay again.
A move already recorded on the ticket continues on restart. If the
old session survived, slop-bot takes it back and stops it before the
successor can use its worktrees. If the new harness fails to start or
cannot take its first message, the worktrees and handover stay available
when you fix the problem and requeue the ticket.

## The default harness and reloads

A ticket that leaves its harness blank runs on the default harness:
`default_harness` in the config file, unless the user has switched it with
`slop-bot harness default <name>`. The switch is for when the default's plan
is nearly used up and agents are busy, so a restart to edit the file is out:
it applies at once, is kept in `state.db` so it outlives a restart, and the
config file isn't edited (it is hand-written and commented).
`slop-bot harness default --reset` goes back to the file's, and `slop-bot
status` shows the default whenever it isn't the file's.

A switch moves only work that hasn't started. A ticket that named its
harness keeps it, and so does one that has been started: its conversation
lives in its harness, and an agent's harness never changes under it.
If the previous harness was removed, a new start parks the ticket as
`misconfigured` until you restore the harness or name another one.
Tickets not yet started that leave their harness blank go to the new
default. A start re-reads the default as it begins, so one the scheduler
picked a moment before the switch goes to the new default too. A switch
needs a harness the daemon has loaded. A switch the daemon can't honour
when it starts, or after a reload (the file no longer configures the
harness, or it doesn't load), is ignored with a warning: blank tickets go
to the file's default, the switch stays in `state.db`, and `harness
default` names it until `--reset` drops it.

`slop-bot config reload` applies the config file's harnesses,
`default_harness`, repos, `doctor.require` and `host` the same way, without a
restart, and lists the other keys it finds changed as needing one (see
[reloading](configuration.md#reloading-without-a-restart)). A harness or repo
in use isn't taken away. A reload that removes or changes a harness with
agents that haven't ended, or a repo agents have worktrees of, is refused,
and nothing of it is applied. Starting agents and reloads exclude each other,
so an agent can't start on a harness while it is being removed.
`slop-bot harness list` shows each harness as the daemon runs it (loaded or
why not, driver, model, default, agents, plan-limit hold) beside doctor's
checks of it, and marks what the file changes until the next reload.

### Cancelling a ticket others wait on

A cancelled ticket still blocks those that wait on it, as what they need was
not done. So cancelling one that unfinished tickets wait on is refused, with
nothing changed, until whoever cancels it says what they do:

- **leave them waiting** (`--keep-blocked`), on purpose
- **lift this blocker** (`--unblock-dependents`), and no other they have
- **wait on another ticket instead** (`--replace-with <id>`), such as the one
  that supersedes it. It may be done already, but not cancelled, and it can't
  wait on them itself.

The choice and the cancellation are one change: both happen or neither does. A
ticket freed by it starts once, and one moved to a replacement doesn't start
in between. An agent may lift only blockers it added, so it may be offered
only the first. The rule is the same with the [team workflow](team_workflow.md)
on and off, for `ticket cancel`, `ticket set --status cancelled`, the MCP tools
and the web pages. It is apart from `--with-children`: an epic cancelled with
its children asks about the tickets outside it that wait on any of them.

One command can cancel and edit other fields. In the team workflow those are
written first, so a ticket that starts to wait at that very moment can refuse
the cancellation with the edit already saved. The refusal says so.

A cancelled ticket that unfinished ones still wait on is under "Needs
attention", with their ids, until it is settled or none of them is left. That
includes those you left waiting, those from before slop-bot asked, and an
issue closed as not planned on GitHub, which slop-bot can't refuse. Cancel it
again with `--unblock-dependents` or `--replace-with`, use **Settle** on the
web page, or lift one with `slop-bot ticket unblock <id> --on <cancelled>`.

Hosts that share a ticket server share this too. [Upgrade the server
first](slop_tickets.md#upgrades): an older one refuses a choice, and says so.
A host still on an older slop-bot is refused such a cancellation by a newer
server and can't choose: unblock the waiting tickets there first, or cancel
from an upgraded host.

### Putting a filing off

An agent-filed ticket no one has taken counts under "Needs attention" until you
assign it, cancel it or put it off. "Not now" on the web page, or `slop-bot
ticket put-off <id> --reason "after the release"`, takes it off the count and
keeps it in a list of its own, with the reason if you gave one. `--undo`, or
**Bring back**, returns it to the count. Assigning or finishing the ticket
clears it. Only you can put a ticket off, not an agent.

Hosts that share a ticket server share this too. Upgrade the server first: an
older one refuses to put a ticket off, and says so. A host still on an older
slop-bot keeps counting the ticket until it is upgraded.

## Checks of the machine

The daemon runs `slop-bot doctor`'s checks when it starts and every hour
after: the config file and briefing, git, tmux and `doctor.require`, each
harness (installed, signed in, its model usable), the repos and
`workspace_dir`. It leaves out the platform checks, which a running daemon
has already passed. They spend no model tokens, and they run in the
daemon's own environment, which its agents get, so they can find what
`doctor` in your shell doesn't.

Each failing check is one item under "Needs attention", in `status` and on
the web page, until it passes. `slop-bot doctor` says how to fix it. While
anything fails the daemon checks again every 5 minutes, so a fix clears the
item without a restart. The log has each check that starts or stops
failing. Warnings, such as a CLI newer than its tested range, are only in
`doctor`'s own report. The last result is kept in memory: a restart checks
again.

## Hosted harness processes

The programmatic harnesses (claude-code, codex, pi) speak their protocol
over stdin and stdout, but their process isn't the daemon's child: it runs
in a tmux session of its own, `rpc-<agent>`, on slop-bot's server (the
one agy's sessions use, see [agy](#agy)). tmux only keeps the process; a
small wrapper, `slop-bot rpc-host`, runs the harness in it:

- **stdin** is a FIFO in the agent's state directory
  (`agents/<agent>/session/`) that the wrapper reads with plain blocking
  reads and copies into an ordinary pipe the harness reads, so a macOS
  kqueue harness (Node) never waits on a FIFO. The wrapper holds the FIFO
  open itself, so the harness never reads EOF just because no daemon is
  writing. Ending a session closes the daemon's end and tells the wrapper
  to let go of its own, and the harness reads EOF once the copy has passed
  everything on.
- **stdout** goes to files, not a pipe: the wrapper copies it into
  segments, starting a new one at the next line past 8MiB. The daemon
  tails them and deletes each one it has read past, so a session keeps
  about one segment on disk however long it runs. A harness never blocks
  on a daemon that isn't reading.
- **stderr**'s last 64KiB and the **exit status** are written when the
  harness exits. The daemon reports the exit once it has read the output
  to its end. A session killed under it (the wrapper gone with no status
  written) is an exit too.
- The daemon sends the wrapper `term`, `kill` and `eof` on a second FIFO,
  so it never signals a process id it read from a file. The harness runs
  in a process group of its own, and the wrapper signals the group.
- The session and its directory are removed once the harness has exited.

**Across a restart.** A daemon stopping for a restart lets go of each
session between two lines of its stdout, and writes a handoff into its
directory: how far into stdout it had dealt with, the driver's turn state,
and the harness codec's state (its permission requests pending, its
request ids, the turn it is in). The harness runs on meanwhile, its output
going to the segments. The next daemon reads the handoff, takes the
session up at that offset (a line half-written at the stop is read whole),
and announces what was pending, so each line is handled once. A harness
that exited meanwhile is read to its end and its exit reported, as if the
daemon had never gone. A session that can't be carried over is stopped as
before and resumed by id: one whose turn is held open for messages being
resent, or whose harness isn't reading its input, or a codex session whose
command the merge guard is still screening. A session that can't be taken up,
left with no handoff (its daemon died) or by a wrapper killed meanwhile,
is ended, and resumed by id. `service stop` and `uninstall` leave a
marker in the service's runtime directory that has the stop end the
sessions instead; one that can't leave it doesn't stop the service.

On macOS, launchd ends only the job's process group, so the tmux server
and these sessions outlive the daemon there too.

Without tmux the harnesses run as the daemon's children, over pipes, and a
restart resumes them by id.

## agy

agy is Google's Antigravity CLI, run as its own TUI in tmux (`tui` driver):
slop-bot types into it and reads its hooks, where the other harnesses are
driven over a protocol.

- **tmux.** Sessions live in a tmux server of their own on socket
  `slop-bot` (`tmux -L slop-bot`), named `agy-<agent>`. Under a user's
  systemd manager the server is started in a transient scope
  (`slop-bot-tmux-slop-bot`), so stopping or restarting the service doesn't
  end the sessions with its cgroup; the unit's `KillMode=mixed` still ends
  the daemon's other children. launchd ends only the job's process group,
  which tmux leaves. Needs tmux 3.4 or later (`doctor` checks).
- **Sessions outlive the daemon.** A daemon stop lets go of them and a
  restart adopts them, see [the lifecycle](#the-agent-lifecycle-and-states).
  Messages reach agy as a pointer ("run `slop-bot inbox`"), and stay in the
  agent's inbox until read. `attach` joins the session.
- **Sidecar.** agy has no flag for a hooks file or a system prompt, so
  slop-bot writes `<worktree>.slop-bot-agy/` beside the primary worktree,
  with `.agents/hooks.json` (the merge guard's `PreToolUse` hook, running
  `slop-bot hook tui`) and `AGENTS.md` (the briefing), and adds it with
  `--add-dir`. Nothing goes into the worktree, where an agent could commit
  it, or into your agy config. The folder is removed when the agent's
  workspace is forgotten. The session also gets `--settings` marking its
  folders trusted.
- **Sign-in.** agy runs on your own login (`~/.gemini`). On a consumer
  Google sign-in, Google's terms may forbid driving agy from another
  program: `doctor` warns once, and the choice is yours. With
  `harnesses.agy.api_key_opt_in: true` and a non-empty `GEMINI_API_KEY`, its
  sessions run on the key (billed per token) through a session-only
  `modelProvider` setting, and your own agy keeps its sign-in. A service
  doesn't read your shell profile: `doctor` says how to import the key into
  it.
- **Effort.** `low` to `max`, as Claude Code.

## The briefing

Every agent is told, in its system prompt, slop-bot's contract with it,
followed by your own briefing. The built-in part is rendered per agent from
`internal/briefing/builtin.md.tmpl`, embedded in the binary so it always
matches the CLI it describes. It covers:

- the ticket, and the lifecycle above, with the merge step depending on
  `AutoMerge`
- when a decision is risky enough to `discuss`
- always ending a turn with a reason, and the nudge count
- asking, messages and their authority, what goes on the ticket versus
  `tell`, and the progress note
- the worktrees (primary first, the agent's working directory), reading each
  repo's own `CLAUDE.md` or `AGENTS.md`, and not creating worktrees
  elsewhere
- the repo lookup
- filing follow-up tickets, blockers, and the urgent rules, for the current
  autonomy setting
- recording debt it notices and doesn't fix with `debt add` where enabled
- harness-specific quirks
- a **CLI reference generated from the command tree** using the
  `slop-bot/agent` annotation. It omits `debt add` when recording is
  disabled for every repo in the briefing's scope.

`briefing_path` names your own briefing, which follows a `---` separator
under the heading "The user's briefing", and wins on workflow choices
(review tools, PR conventions, how to merge). It is read at each agent
start, so an edit applies to the next agent with no restart. An empty path
means none; a path that can't be read is an error, never silently skipped.
`install` writes a stub at `~/.config/slop-bot/briefing.md`.

The rendered briefing is written to
`$XDG_STATE_HOME/slop-bot/agents/<agent>/briefing.md`, never into the
worktree.

## The trust model

Isolation between agents, and between agents and the user, is **advisory,
and the risk is accepted**. It stops mistakes, not malice.

- The control socket is a unix socket in a mode-0700 directory, and the
  daemon checks the peer's uid. Anything running as you can reach it.
- Each agent gets a random token, in `SLOP_BOT_AGENT_TOKEN`, stored only as
  a hash. A call with a token is that agent's, scoped to its own ticket:
  it can't set `AutoMerge`, message as the user, or move a ticket out of
  `discussion`. A call with no token is the user's. An unknown token (from an
  ended agent, say) is refused, not treated as the user.
- But an agent runs as you, with your filesystem, your credentials and
  `permissive` mode on by default (no permission prompts). It can read
  another agent's token from the process environment, or edit
  `slop-bot-config.yaml`, if it tries. The restrictions keep a well-behaved
  agent inside its ticket; they don't contain a hostile one.
- The harness environment is the daemon's, minus a denylist: API keys
  (unless `api_key_opt_in`), Claude Code's parent-session variables (not
  `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_*` or `CLAUDE_CODE_SKIP_*_AUTH`),
  and other agents' tokens.
- The merge flag is policy in the briefing, backed by a guard that refuses
  obvious merges (`gh pr merge`, a push to the default branch) on a ticket
  without `AutoMerge` until you run `slop-bot tell <agent> --merge`. Claude
  Code, pi and agy have the guard through a pre-tool hook. Codex has it
  through its command approvals: every command in permissive mode (the
  default), otherwise only those that ask to leave the sandbox. It has none
  in the TUI after `attach`. The guard is advisory: an agent with a
  shell can get round it. See [merge_guard.md](merge_guard.md).
- `agy` runs on a Google sign-in whose consumer terms may forbid driving it
  from another program. `doctor` says so once; whether to proceed is your
  call. With `api_key_opt_in` and a `GEMINI_API_KEY`, agents run agy on the
  key instead (billed per token), set for their sessions only.

Run slop-bot only against repos and on machines where an agent running as
you is an acceptable risk.
