# Team workflow: lead / dev / reviewer

The opt-in team workflow (`workflow.enabled: true`) adds role hand-offs over
the existing ticket and agent machinery. It is stored in `state.db`
(`workflow_tickets`), so it works with local and GitHub ticketing alike; with
the workflow off (the default) slop-bot keeps its single-agent briefing.

## Roles and stages

| Kind | Role | What it does |
| --- | --- | --- |
| `epic` | `lead` | Takes a human request, breaks it into child dev tickets (with blockers for ordering), wakes when a child PR is ready to merge, merges it and marks the child done; may file a deploy ticket. Submits the epic for human review (`slop-bot review submit`) and closes it done once approved. |
| `task` | `dev` | Implements one ticket in its worktrees, tests locally, opens/updates the PR, then runs `slop-bot review submit --pr <url>`. It is released after submitting and its conversation is kept for a fix round. |
| `task` | `review` | A fresh agent context (no dev transcript) reviews the PR, runs checks, comments with `gh`, then runs `slop-bot review approve` or `slop-bot review request-changes --note ...`. It never merges. |

Stages shown in the API/UI: `lead_intake`, `lead_working`, `dev_ready`,
`dev_working`, `in_review`, `reviewing`, `changes_requested`, `approved`,
`merging`, `done`, `blocked`.

Epic lifecycle:

```
human request -> epic/lead (lead_intake)
lead starts work -> lead_working
lead --review submit--> in_review (lead stays live/parked)
human --approve--> approved -> lead woken, closes epic done
human --request-changes--> changes_requested -> lead woken to act and resubmit
```

```
human request -> epic/lead
lead -> child dev tickets (task/dev, blocked-on edges)
dev --review submit--> fresh reviewer (task/review, dev context kept)
reviewer --request-changes--> dev resumed in its old conversation (worktrees kept)
dev --review submit--> fresh reviewer
reviewer --approve--> approved (lead woken to merge); lead merges, marks child done
```

Role instructions are built into the briefing; add site-specific notes with
`workflow.lead_instructions`, `workflow.dev_instructions` and
`workflow.review_instructions` in the config.

## Commands

Rules are enforced by the daemon (the agent's token names its ticket):

```sh
slop-bot review submit --pr https://github.com/OWNER/REPO/pull/N [--note ...]
slop-bot review approve [--note ...]
slop-bot review request-changes --note "..."   # itemised feedback
slop-bot wait --note "..."                     # park between turns waiting for the workflow
```

A person accepts or sends back a ticket in review (epic or task) from the UI
drawer's **Human review** buttons, or:

```sh
slop-bot ticket approve <id> [--comment "..."]
slop-bot ticket request-changes <id> [--comment "..."]
```

The API equivalent is `POST /v1/tickets/{id}/decision` with
`{"action": "approve" | "request-changes", "comment": "..."}`.

Humans and agents can also use the CLI or the stdio MCP server:

```sh
slop-bot mcp   # stdio MCP: ticket_list/get/create/update/delete/comment/assign/block,
               #            review_*, wait, status, tell
```

The MCP and CLI cover the same human/agent operations, except things that
only make sense at a terminal (`attach`, `detach`, `watch`, `transcript`).

A human comment or ticket edit through the API/UI/CLI is delivered to the
ticket's owner: the lead for an epic, the dev for a task — never the
reviewer. If the owner is parked or idle it is woken with `slop-bot tell`;
if it has ended it is revived (a successor resumes its conversation) and the
comment is handed to it. Comments on a finished ticket revive the owner and
reopen the ticket so it can act on them.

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

## State machine details

- In the team workflow, a human `ticket create --kind task` starts status
  `open`; an agent-filed workflow task starts `preparing` (ticketing still
  allows an agent to file only preparing) and moves to `in_progress` when its
  dev role starts. A task that is still blocked stays unstarted — no agent is
  spawned for it and its status is not advanced — until its blockers are
  done, so a blocked ticket doesn't hold a worker slot; the lead's ticket
  carries the plan instead. See [state_machine.md](state_machine.md) for the
  full trigger table.
- A periodic backstop (`leadSweep`, every 10 minutes) nudges the live lead of
  each open epic that still has active tickets to check for anything stuck
  (waiting on a human, an unmerged PR, a failed step). It does not wake a
  lead for closed epics with nothing active.
- A dev submits with `review submit`: the workflow row becomes
  `role=review, stage=in_review`, `PR` is recorded, and the dev agent ends
  with its worktrees kept (`moved_to` marks the successor). The scheduler
  starts a fresh reviewer agent on the same ticket.
- `request-changes`: `role=dev, stage=changes_requested`; the reviewer ends,
  the scheduler starts a dev agent that resumes the previous dev's harness
  conversation in the same worktrees (with the review feedback in its
  handover brief).
- `approve`: `role="", stage=approved`; the reviewer ends with no successor.
  The lead agent on the ticket's parent epic is woken with the PR URL.
- Tasks are reviewed automatically by the fresh reviewer agent; the UI only
  offers Approve / Request Changes for an epic's human review. The API/CLI
  still accept a person's approve/request-changes on a task as an explicit
  override applying the same transitions. On an epic it moves `in_review` to
  `approved` or `changes_requested` and wakes (or revives) the epic's live
  lead, which acts and resubmits or, once approved, marks the epic done.
- The lead stays live and parked across `in_review`; one lead serves each
  epic until it closes, and leads, devs and reviewers each run in their own
  concurrency pool (`concurrency.leads/devs/reviewers.max_active`).
- `ticket set --status done|cancelled` (optionally with `--comment`) moves
  the workflow row to `done`. A parent lead may close a merged child from
  `preparing`, `open` or `in_progress` with status+comment only; blockers and
  other agents are still refused.
- When a PR merges, the webhook's `pull_request closed/merged` event or the
  poll backstop's review refresh does **not** close the ticket itself. It
  records stage `merging` (role cleared) and escalates to the epic's lead
  (`slop-bot ticket set <id> --status done --comment ...`); the lead assesses
  the merge and either marks the ticket done or files any follow-up/deploy
  ticket. A parent (lead) agent is allowed to move a child ticket to `done`;
  if no lead is live the escalation leaves a ticket comment for the person.
  A reviewer still running after the merge may `review approve`: its verdict
  and comment are recorded, the reviewer ends cleanly, and the workflow stays
  in `merging` for the lead's close.
  With no forge, a person marks it done with the UI edit dialog, CLI, or MCP
  `ticket_update`.

## Migrating old state.db workflows

The team-workflow state used to live in `state.db` (`workflow_tickets` and
`workflow_sessions`). `workflowmigrate.Run` moves those rows into the
ticketing workflow tables, reading `state.db` read-only (nothing in it is
created, migrated or written) and importing through
`TicketingSystem.ImportWorkflow`.

Before running it, stop slop-bot and back up both databases:

- `state.db` and, if present, `state.db-wal` and `state.db-shm`;
- the tickets database (`tickets.db`) that slop-bot uses for local ticketing.

Run the migration before starting the daemon that uses the workflow tables.
It is safe to run again after a crash or partial run: existing workflow rows
are counted Existing and never overwritten; rows whose target ticket is gone
are reported Missing and skipped. The report also lists any Corrections:
a ticket's own status wins over a stale workflow row (finished/cancelled rows
are moved to those stages, a reopened ticket goes back to the first stage),
and old approved tasks return to `in_review` because their approval is not
tied to a commit. A missing PR URL is looked up in the stored reviews; with
no review either, the PR is left unknown and not closable by an agent.
