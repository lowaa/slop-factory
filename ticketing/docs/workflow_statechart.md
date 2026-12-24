# Team workflow statechart

The task and epic charts live in `ticketing/tickets` on `go-statechart`.
`WorkflowDefinition` returns the chart for a ticket's kind. `workflow.enabled`
is only the default for new tickets (off by default): an explicit workflow
ticket uses this chart either way, and a ticket outside it has no chart.

This table is the whole rule: every stage, event and caller is a row here or
dropped unchanged. `workflow_table_test.go` drives every row and refuses every
other stage x event x caller combination.

Context: `Lead`/`Dev`/`Reviewer` are current recorded owners; `Workers` is
every agent id recorded while working the task in the dev role (appointed dev,
start, resume, submit or dev cancel) plus any lead who took over that work;
survives replacement, harness moves and reopen; `PRs` are the ticket's PRs;
`Approved` stores the approved commit per PR; `MergedWithoutReview` remembers
an unapproved merge; `OpenChildren` lists an epic's open children.

Who: `dev`/`reviewer`/`lead` are the recorded owners (`reviewer` not in
`Workers`), `user` a person, `system` the scheduler or forge. Internal events
keep the stage and update context. Conditions: `never_started` (no agent ever
started, survives reopen); `no_pr` sets `NoPR`/`NoPRReason` with no PRs and is
refused if slop-bot reported a PR/commits or a PR is known; `prs` submits
`pr1@h1`; `pr_known` knows `pr1@h1`; `approved` stores `pr1->h1`;
`approved_merge`/`approved_head_mismatch` merge `pr1@h1` matching/differing
from `Approved[pr1]`; `hand_merge` has no matching approval; `merged`/
`merged_without_review` mean `pr1@h1` merged with/without approval; `reason`
is non-empty; `no_open_children`/`open_children` mean none/open `t1`;
`with_children` has the user's cancel cancel `t1` too; `review_prompt` records a positive prompt count for the recorded reviewer past any count already recorded for them; `review_abandon` means the round used its reviewer attempts without a verdict; `review_again` means a person commented on an abandoned review to start another round; `review_open` means the round has not been abandoned and has a reviewer attempt left; `head_matches` names
`pr1->h1` matching the head (a user approval with no named commits is allowed;
when it names commits it is held to them); `all_merged`/`not_all_merged`
say whether every PR is already merged (an approval then goes straight to
`merging`); `role_dev`/`role_reviewer`/`role_lead`
appoint a successor and `not_worker` says the appointed reviewer is not in
`Workers`; `partial_merge` means one of two PRs merged, so the stage stays until
all merge.

| Chart | Stage | Event | Who | Condition | Result |
| --- | --- | --- | --- | --- | --- |
| task | dev_ready | start_work | dev | - | dev_working |
| task | dev_ready | mark_done | user | - | done |
| task | dev_ready | mark_done | lead | never_started | done |
| task | dev_ready | cancel | user,lead | - | cancelled |
| task | dev_ready | pr_merged | system | hand_merge | merging |
| task | dev_ready | pr_merged | system | partial_merge | dev_ready |
| task | dev_ready | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | dev_ready |
| task | dev_working | submit | dev | prs | in_review |
| task | dev_working | submit | dev | no_pr | in_review |
| task | dev_working | mark_done | user | - | done |
| task | dev_working | cancel | user,lead,dev | - | cancelled |
| task | dev_working | pr_merged | system | hand_merge | merging |
| task | dev_working | pr_merged | system | partial_merge | dev_working |
| task | dev_working | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | dev_working |
| task | in_review | reviewer_start | reviewer | - | reviewing |
| task | in_review | review_prompt | system | review_prompt | in_review |
| task | in_review | review_abandon | system | review_abandon | in_review |
| task | in_review | review_again | user | review_again | in_review |
| task | in_review | approve | user | not_all_merged,head_matches | approved |
| task | in_review | approve | user | all_merged,head_matches | merging |
| task | in_review | request_changes | user | - | changes_requested |
| task | in_review | mark_done | user | - | done |
| task | in_review | cancel | user,lead | - | cancelled |
| task | in_review | pr_merged | system | hand_merge | merging |
| task | in_review | pr_merged | system | partial_merge | in_review |
| task | in_review | pr_head_moved | system | pr_known | in_review |
| task | in_review | pr_closed | system | pr_known | changes_requested |
| task | in_review | pr_opened | system | pr_new | in_review |
| task | in_review | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | in_review |
| task | reviewing | review_prompt | system | review_prompt | reviewing |
| task | reviewing | review_abandon | system | review_abandon | reviewing |
| task | reviewing | review_again | user | review_again | reviewing |
| task | reviewing | approve | user | not_all_merged,head_matches | approved |
| task | reviewing | approve | user | all_merged,head_matches | merging |
| task | reviewing | approve | reviewer | not_all_merged,head_matches | approved |
| task | reviewing | approve | reviewer | all_merged,head_matches | merging |
| task | reviewing | request_changes | user,reviewer | - | changes_requested |
| task | reviewing | mark_done | user | - | done |
| task | reviewing | cancel | user,lead | - | cancelled |
| task | reviewing | pr_merged | system | hand_merge | merging |
| task | reviewing | pr_merged | system | partial_merge | reviewing |
| task | reviewing | pr_head_moved | system | pr_known | reviewing |
| task | reviewing | pr_closed | system | pr_known | changes_requested |
| task | reviewing | pr_opened | system | pr_new | reviewing |
| task | reviewing | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | reviewing |
| task | changes_requested | start_work | dev | - | dev_working |
| task | changes_requested | mark_done | user | - | done |
| task | changes_requested | cancel | user,lead,dev | - | cancelled |
| task | changes_requested | pr_merged | system | hand_merge | merging |
| task | changes_requested | pr_merged | system | partial_merge | changes_requested |
| task | changes_requested | pr_head_moved | system | pr_known | changes_requested |
| task | changes_requested | pr_opened | system | pr_new | changes_requested |
| task | changes_requested | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | changes_requested |
| task | approved | mark_done | user | - | done |
| task | approved | mark_done | lead | no_pr | done |
| task | approved | mark_done | system | no_pr,no_lead | done |
| task | approved | request_changes | user,lead | reason | changes_requested |
| task | approved | pr_merged | system | approved_merge | merging |
| task | approved | pr_merged | system | hand_merge | merging |
| task | approved | pr_merged | system | approved_head_mismatch | merging |
| task | approved | pr_merged | system | partial_merge | approved |
| task | approved | pr_head_moved | system | pr_known,approved | in_review |
| task | approved | pr_closed | system | pr_known,approved | changes_requested |
| task | approved | pr_opened | system | pr_new | in_review |
| task | approved | cancel | user,lead | - | cancelled |
| task | approved | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | approved |
| task | merging | mark_done | user | - | done |
| task | merging | mark_done | lead | merged | done |
| task | merging | mark_done | system | merged,no_lead | done |
| task | merging | mark_done | lead | merged_without_review,reason | done |
| task | merging | cancel | user | - | cancelled |
| task | merging | appoint | system | role_dev/role_lead/role_reviewer,not_worker,review_open | merging |
| task | merging | pr_opened | system | pr_new | in_review |
| task | done | reopen | user | - | dev_ready |
| task | cancelled | reopen | user | - | dev_ready |
| epic | lead_intake | start_work | lead | - | lead_working |
| epic | lead_intake | mark_done | user | no_open_children | done |
| epic | lead_intake | cancel | user | no_open_children | cancelled |
| epic | lead_intake | cancel | user | open_children,with_children | cancelled |
| epic | lead_intake | appoint | system | role_lead | lead_intake |
| epic | lead_working | submit | lead | - | in_review |
| epic | lead_working | mark_done | user | no_open_children | done |
| epic | lead_working | cancel | user | no_open_children | cancelled |
| epic | lead_working | cancel | user | open_children,with_children | cancelled |
| epic | lead_working | appoint | system | role_lead | lead_working |
| epic | in_review | approve | user | head_matches | approved |
| epic | in_review | request_changes | user | - | changes_requested |
| epic | in_review | mark_done | user | no_open_children | done |
| epic | in_review | cancel | user | no_open_children | cancelled |
| epic | in_review | cancel | user | open_children,with_children | cancelled |
| epic | in_review | appoint | system | role_lead | in_review |
| epic | changes_requested | start_work | lead | - | lead_working |
| epic | changes_requested | mark_done | user | no_open_children | done |
| epic | changes_requested | cancel | user | no_open_children | cancelled |
| epic | changes_requested | cancel | user | open_children,with_children | cancelled |
| epic | changes_requested | appoint | system | role_lead | changes_requested |
| epic | approved | mark_done | user | no_open_children | done |
| epic | approved | mark_done | lead | no_open_children | done |
| epic | approved | cancel | user | no_open_children | cancelled |
| epic | approved | cancel | user | open_children,with_children | cancelled |
| epic | approved | appoint | system | role_lead | approved |
| epic | done | reopen | user | - | lead_intake |
| epic | cancelled | reopen | user | - | lead_intake |

Cross-chart rules are in the rows too: every active stage has `user` mark
done and `user`/`lead`/`dev` cancel where that caller may; every task stage up
to `approved` has `pr_merged` for a hand merge; every active stage has
`appoint`; terminal `done`/`cancelled` only have `user` reopen.

Refusals not rows: a reviewer in `Workers` (or not the recorded reviewer)
cannot start or decide a review; a named verdict whose commit differs from a
moved PR head is refused; `approved` -> `changes_requested` without a reason
is refused; a lead closing a started `dev_ready` task, an epic with open
children, a system closing a `merged_without_review` ticket, an appointed
reviewer already in `Workers`, or a `submit` claiming no PR when slop-bot
reported a PR/commits/a known PR are all refused. So is a `cancel` that would
leave unfinished tickets waiting on the ticket, or on a child cancelled with
it, unless it carries a decision about them (`dependents`). Effects: `pr_closed` tells
the owner; every merge without approval tells the user as it happens;
`WithChildren` emits a cancel-children effect; done and cancel stop live
agents. A submit keeps a merged PR (and carries a merged PR forward even if
the new submit omits it); reopen clears approval, reviewer, PR and merge
records while keeping history, `Workers` and `EverStarted`.

Reviewer verdict prompts and replacement: while a task is in `in_review` or
`reviewing`, a reviewer whose turn ends without recording a verdict is
prompted (at most twice, counted per reviewer in the shared workflow row and
reset by a verdict, a new round, a PR head move, or a new reviewer) with the
exact approve and request-changes commands and the commits it was given. If it
still records no verdict after the second prompt, it releases the ticket so
the scheduler starts a fresh reviewer (a reviewer that dies or whose turn
fails does the same after recovery gives up). Each review round allows two
reviewer attempts, recorded as `ReviewAttempts` in the shared workflow row
alongside the prompt count: the first reviewer and one fresh replacement.
An attempt is counted when the reviewer is appointed, before its harness has
finished starting, so stopping the daemon during a start uses up that attempt.
When the replacement also records no verdict, the scheduler records
`ReviewAbandoned`, tells the user with the ticket and PR context, and stops
relaunching reviewers; the ticket stays unapproved. Verdicts (approve or
request changes), a new submission, reopen, a PR head move and PR
opened/closed reset the round's prompts, attempts and abandoned flag. PR
comments are never verdicts. A person's comment on an abandoned review opens a fresh round (clearing the prompt count, attempts and abandoned flag through `review_again`); an agent or system caller cannot. A
starting failure that the chart refuses is parked `misconfigured` even from
`in_progress`, so the scheduler fails it once, tells the user once and waits.
