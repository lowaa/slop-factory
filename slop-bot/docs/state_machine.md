# Ticket and workflow state machine

This is the single trigger table for ticket status and team-workflow stage
changes. Ticket status rules live in `ticketing/tickets`; workflow triggers
live in `internal/daemon/tickets.go`, `internal/agents/spawn.go` and
`internal/agents/workflow_decide.go` / `review.go`.

## Ticket status

Ordinary transitions: `preparing -> open -> in_progress -> done`, plus
cancellation from non-terminal states and user-only discussion/reopen moves.
Agents do not start or open tickets other than their own, agents file only
`preparing`, and the user is the only one who reopens a terminal ticket. A
blocked ticket cannot enter `in_progress` nor start work. `done` is reached
from `in_progress`: outside the team workflow a blocked ticket under way may
still get there, as it always could; a ticket in the workflow
(a workflow row, whichever way `workflow.enabled` is set) can't while blocked. In the
workflow only, a parent agent may close its child `done` from `preparing`,
`open` or `in_progress` with only a status and comment; a blocker still
refuses it. The daemon supplies the parent from the child's workflow row, so
the route, CLI and merge escalation all use the same parent-close path;
outside the workflow an agent finishes only its own ticket, and others get
`ErrStatusNotPermitted`.

## Workflow triggers

| Trigger | Ticket status | Workflow stage / role |
| --- | --- | --- |
| Human creates epic (`--kind epic` or no kind) | `preparing` | `epic`, `lead_intake` / `lead` |
| Human creates task (`--kind task [--parent epic]`) | `open` | `task`, `dev_ready` / `dev` |
| Agent files workflow task (default/`--kind task`) | `preparing` | `task`, `dev_ready` / `dev` |
| Lead role starts | `preparing`/`open` unblocked -> `in_progress` | `lead_intake`/`changes_requested` -> `lead_working` / `lead` |
| Dev role starts | `preparing`/`open` unblocked -> `in_progress` | `dev_ready`/`changes_requested` -> `dev_working` / `dev` |
| Reviewer role starts | stays `in_progress` | `in_review` -> `reviewing` / `review` |
| Dev/lead submits for review | stays `in_progress` | `in_review` / `review` or `lead` |
| Reviewer/lead approves | stays `in_progress` | `approved` / no role |
| Reviewer requests changes | stays `in_progress` | `changes_requested` / owner role |
| Reviewer approves after merge | stays `in_progress` | stays `merging` / no role; records `ReviewAgent` + comment, ends reviewer |
| PR merged escalation | stays as-is (reopened if terminal) | `merging` / no role; wakes lead or comments |
| Blocked workflow task in `preparing` | stays `preparing` | not spawned, no slot, no advance; unblocking starts and advances |
| `ticket set --status done|cancelled [--comment]` | `done`/`cancelled` | `done` / no role |
| Parent lead closes merged child with status+comment | `done` | `done` / no role |
| Human comment/decision revives finished ticket | reopened `open` | owner role, working stage (`dev_working`/`lead_working`) |

Deliberately unreachable: a blocked ticket entering `in_progress` (or, in
the workflow, `done`), an agent opening/starting a ticket it does not own,
an agent moving another ticket's status (bar a workflow parent closing its
child), and a reviewer approving after `merging` resetting
the stage backwards.
