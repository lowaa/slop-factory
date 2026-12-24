# Team workflow: lead / dev / reviewer

The opt-in team workflow adds role hand-offs over the existing ticket and
agent machinery. Its chart lives in the ticketing module and the state is
stored with the ticket (a workflow row in the ticketing database), so it
works with local and GitHub ticketing and across machines sharing the
ticketing service. `slop-bot/internal/teamflow` is the one place slop-bot
asks whether a ticket is in the workflow and sends its changes to the chart.
`workflow.enabled` (default off) decides whether new tickets the user files start
in the workflow; an agent's ticket follows the ticket it was filed from, and a
ticket that already has a workflow row stays in it. With no
workflow row, slop-bot keeps its single-agent briefing.

An installation that has never used the workflow has no workflow rows and
behaves exactly as before. Old workflow rows in `state.db`'s
`workflow_tickets` table are not read or migrated: starting the workflow
refuses with a plain message that says how many old rows it found, so they
can be dealt with deliberately.

## Roles and stages

| Kind | Role | What it does |
| --- | --- | --- |
| `epic` | `lead` | Takes a human request, files child dev tickets, wakes when a child PR is ready to merge, merges it and closes the child; submits the epic for human review and closes it once approved and its children are done or cancelled. |
| `task` | `dev` | Implements one ticket in its worktrees, opens/updates the PR and submits for review (`slop-bot review submit --pr <url>`). Its conversation is kept for a fix round. |
| `task` | `review` | A fresh agent reviews the PR, comments and runs `slop-bot review approve` (naming the commits it reviewed) or `request-changes --note ...`; it never merges and cannot approve its own dev's work. |

Chart stages: `lead_intake`, `lead_working`, `dev_ready`, `dev_working`,
`in_review`, `reviewing`, `changes_requested`, `approved`, `merging`, `done`,
`cancelled`. A task finishes the way it started: `dev_ready` -> `dev_working`
-> `in_review` -> `reviewing` -> `approved` -> `merging` -> `done` (with
`changes_requested` sending it back to `dev_working` and `done`); an epic
needs a person to approve it and all its children to be finished before the
lead closes it.

Role instructions are built into the briefing; add site-specific notes with
`workflow.lead_instructions`, `workflow.dev_instructions` and
`workflow.review_instructions` in the config.

## Commands

```sh
slop-bot review submit --pr https://github.com/OWNER/REPO/pull/N [--note ...]
slop-bot review approve [--note ...]
slop-bot review request-changes --note "..."   # itemised feedback
slop-bot wait --note "..."                     # park between turns waiting for the workflow
```

A person accepts or sends back a ticket in review from the UI drawer's
**Human review** buttons, or:

```sh
slop-bot ticket approve <id> [--comment "..."] [--commit pr=commit ...] [--yes]
slop-bot ticket request-changes <id> [--comment "..."]
slop-bot ticket cancel <id> --with-children   # an epic with open children needs this
```

Approvals name the commits the approver was shown. The CLI and web drawer
show the ticket's current PR heads (the CLI prints them and asks, or takes
`--commit pr=commit`), send those commits with the approval, and reload (a
moved head refuses the approval) rather than approving commits that changed
underneath them. A reviewer agent sends the heads it was given when it
started, so a commit pushed during its review is never covered. `review submit`
says "no PR" only when there is genuinely no PR: it is refused if slop-bot
knows a PR for the ticket or commits on its branch.

The API equivalent is the `ReviewDecision` RPC with `{"id": "...", "action":
"approve" | "request-changes", "comment": "...", "reviewed": {pr: commit}}`.

For a child ticket whose parent epic is shared as a GitHub issue, `review
submit` also checks each open submitted PR's body and closing issue references
before moving the ticket to `in_review`: a PR in the parent issue's own
project must say `Part of #N` (or `Part of owner/repo#N`), and every PR must
not have the parent among GitHub's closing issues (which includes a negated
"do not close #N"). Already-merged PRs are skipped. On failure it refuses
with the parent issue and how to fix the body, leaving the ticket with the
dev; if the forge couldn't be read it asks the agent to try submitting again.

Humans and agents can also use the CLI or the stdio MCP server:

```sh
slop-bot mcp   # stdio MCP: ticket_list/get/create/update/delete/comment/assign/block,
               #            review_*, wait, status, tell
```

Cancelling an epic that still has open children refuses unless the caller
names those children explicitly: `--with-children` on the CLI/API, the
checkbox listing them in the web edit dialog, the same field in the MCP tool
and the Connect management API. The open children are cancelled too, even
when a child has no workflow row.

Tickets outside the epic may wait on it or on its children. As for any
ticket, cancelling then also needs [a choice about
them](concepts.md#cancelling-a-ticket-others-wait-on), made once for them all.

A human comment or ticket edit through the API/UI/CLI is delivered to the
ticket's owner: the lead for an epic, the dev for a task — never the
reviewer. If the owner is parked or idle it is woken with `slop-bot tell`;
if it has ended it is revived (a successor resumes its conversation) and the
comment is handed to it. Comments on a finished ticket revive the owner and
reopen the ticket so it can act on them; the edit that finished or cancelled
it does not reopen it.

## GitHub

- Incoming webhooks: `web.enabled` + `web.listen` + `web.github_webhook_secret`, served at
  `web.github_webhook_path` (default `/hooks/github`). The poll backstop
  (`web.poll_interval`, default 2m) refreshes PR reviews for tickets in the
  review half of the workflow, and the GitHub ticketing backend keeps its own
  issue/comment poll.
- With the GitHub ticketing backend, every ticket is backed by a GitHub
  issue: its title and description come from GitHub and local `PATCH` calls
  for those two fields are refused, and comments sync both ways through the
  GitHub projection. Local tickets remain local-only in this pass.
- Webhook events reach a ticket's live agent as untrusted notices, never as
  the user's message; see [github_webhooks.md](github_webhooks.md).
- A failed check on a PR's current head reaches the ticket's live agent as
  a notice; if its agent has ended it goes to the epic's live lead for a
  task, and if no lead is live it goes to the user's inbox. The fallback is
  logged and the notice is never dropped. It answers no open question and
  authorises nothing: approval stays until a new push clears it, and the
  lead decides whether to re-run or request changes. With a required-checks
  list, only required checks notify; with no list set, or the list
  unreadable, every finished failed check notifies and says required-ness
  is unknown. Each run notifies once across `check_run` and `workflow_run`
  deliveries, keyed by run id, so a re-run failing again on the same commit
  notifies again. Stale commits and unfinished runs do not notify.
- PR merged, new commits after approval, and PR closed without merging are
  reported to the chart as workflow events; the chart moves stage and ticket
  status in one transaction. A commit after approval sends the task back to
  `in_review`; a merge checks the approved commit; a hand merge before
  approval is flagged merged-without-review, tells the user when it happens,
  and needs the user or the lead with a reason to close; closing a PR without
  merging sends it back to `changes_requested` and tells the owner.

## Durable effects and restart

`ChangeWorkflow` writes the stage, context and hand-over message in one
ticketing transaction and returns the effects the chart asks for. slop-bot
records a durable journal entry in `state.db` first, calls ticketing with a
request id, stores the returned effects and applies them idempotently
(stopping live agents, telling the user or owner, cancelling an epic's open
children, delivering messages) with per-effect progress. If slop-bot stops
after the transition and before an effect, the next start replays the same
request id (getting the stored effects without moving the stage again) and
finishes what is owed. Messages are acknowledged per ticket and message id;
on restart the role journal and undelivered messages are reconciled from the
ticketing workflow rows without changing their worker set or approved
commits.

If a non-user close or cancel is refused because the ticket is in
`discussion` ("waiting for the user's decision"), the journal entry stays
waiting and is retried when the user resolves the discussion.

## State machine details

- The chart in `ticketing` is the single source of truth for a workflow
  ticket's stage, recorded role owners, worker set, PRs and approved commits.
  A person can mark a workflow ticket done from any active stage; a lead may
  close a merged child, a no-PR approved task, or a never-started child; an
  epic closes only after human approval and when its children are all done or
  cancelled.
- A task's dev and reviewer are recorded by the scheduler as successors; the
  worker set keeps every agent that worked the task (including a lead who
  took over its work) so none of them can review it. `workflow.enabled` off
  stops new tickets the user files starting in the workflow but does not rewrite
  existing rows.
- A blocked ticket stays unstarted — no agent is spawned for it and the
  workflow does not advance it — until its blockers are done.
- Closing or reopening the GitHub issue for a workflow ticket is a chart event
  as the user: closing marks a nonterminal ticket done (or puts the issue back
  if the chart refuses), and reopening a finished ticket starts a new round.
- The PR poll still sweeps workflow rows when `workflow.enabled` is off; the
  flag stops new tickets the user files entering the workflow, not existing ones
  finishing.
- A periodic backstop (`leadSweep`, every 10 minutes) nudges the live lead of
  each open epic with active tickets to check for anything stuck. It does not
  wake a lead for closed epics with nothing active, nor for lead-filed tickets
  waiting for the user to accept them (autonomy off).
- Reopening a workflow ticket is a user action and starts a new round,
  clearing approval, reviewer, PR and merge records while keeping history,
  the worker set and the ever-started flag. Cancelling or finishing stays so
  unless the user reopens it.
