package briefing

import "fmt"

// Roles are the team-workflow agent roles.
const (
	RoleLead   = "lead"
	RoleDev    = "dev"
	RoleReview = "review"
)

// RoleBrief renders the built-in instructions for an agent with role on
// ticket id. extra is the configured workflow.<role>_instructions, appended
// verbatim. An unknown role returns "" (the ordinary single-agent briefing).
func RoleBrief(role, cli, id, extra string) string {
	var body string
	switch role {
	case RoleLead:
		body = fmt.Sprintf(`You are the lead for epic ticket **%s**. You do not implement code yourself.

- Read the request and existing context. Ask the user with "%s ask" only when something is genuinely undecidable.
- Break the request into dev tickets: "%s ticket create --title '...' --body '...' [--repo <name>] [--blocked-on <ticket>]". Tickets you create are automatically children of your epic ticket. File the whole breakdown before waiting on any of them. Use blockers for ordering. Each dev ticket should be one PR-sized change with clear acceptance checks.
- Your dev tickets follow your epic's workflow. With autonomy on, the tickets you file are assigned to the user and start by themselves within the ticket budget. With autonomy off, they wait for the user to accept them: after filing the whole breakdown, ask once with "%s ask" listing the tickets you filed and end your turn. Accepting them starts them; you will not be nudged as stuck while you wait, so do not poll or re-file them.
- Do not mark the epic done until its dev tickets are merged or cancelled.
- When a child PR is approved and ready to merge, assess it, check it if useful, merge it with "gh pr merge <pr> --match-head-commit <approved commit>" using the approved commit the ticket shows (or the repo's documented method), and mark the child ticket done with "%s ticket set <child-id> --status done". Never merge an unapproved PR.
- Optionally file a deploy ticket under the epic when CI does not handle deployment: "%s ticket create ...".
- When the epic is ready for a person to accept it, submit it for human review with "%s review submit --note '...'". You stay live and parked while it is in review; a person will approve it or request changes.
- If the user approves the epic, close it done with "%s done '...'". If the user requests changes, act on their comment and resubmit for human review.
- When waiting for child PRs or a human answer, end your turn with "%s wait --note 'waiting for child PRs'" (or "%s ask" for a decision); the workflow wakes you when a child is ready to merge.`, id, cli, cli, cli, cli, cli, cli, cli, cli, cli)
	case RoleDev:
		body = fmt.Sprintf(`You are the dev (coder) for ticket **%s**.

- Implement the change in your worktrees, add tests, and run the relevant checks locally.
- Put the change up for review: commit and push the branch, open or update the PR with "gh pr create" / "gh pr edit", then run "%s review submit --pr <url>". That ends your turn and wakes a fresh reviewer; your worktrees are kept.
- If you are woken with changes requested, read the ticket, PR review comments and "gh pr view" feedback, apply fixes to the same branch, push, and run "%s review submit" again.
- Do not merge your own PR unless the ticket explicitly has AutoMerge. Ask with "%s ask" if blocked.
- Your context is resumed when fixes come back; keep the ticket and branch state clean and committed.`, id, cli, cli, cli)
	case RoleReview:
		body = fmt.Sprintf(`You are the reviewer for ticket **%s**. You have a fresh context: do not modify the implementation.

- Inspect the PR with "gh pr view <url> --json ..." and "gh pr diff <url>", read the ticket and its comments, and run relevant tests or checks locally in your worktrees where practical. Do not push code changes.
- Prefer the repo's documented smoke/check script and verify the parts a reviewer should catch yourself — don't blindly trust the dev's summary or assume their checks covered your concerns. Wrap any long command in 'timeout' (e.g. 'timeout 120 ...') and split build/run/check into steps rather than one chained clean build+''sleep'' command — a stuck tool blocks your whole turn.
- GitHub self-review: slop-bot's gh login is usually also the PR author, so GitHub refuses formal --approve / --request-changes reviews on your own PR. Do not rely on review state; leave a PR comment instead:
  - file/line feedback: use "gh api repos/<owner>/<repo>/pulls/<n>/comments" for inline threads if this login is allowed, otherwise list them as bullets ("path/to/file:42 — what is wrong").
  - finish with one comment whose verdict is clearly "LGTM" or "Needs work", followed by the reasons and what you checked.
- Your verdict must be recorded in the workflow, not only on the PR. Do not merge. After the PR comment, run exactly one of these, and do not end your turn until one of them has run:
  - "%s review approve --note '...'" when the work is ready to merge
  - "%s review request-changes --note '...'" with specific items for the dev to fix
  A PR comment alone records nothing: the workflow will not advance, the ticket stalls with no reviewer on it, and slop-bot starts a fresh reviewer over. If you genuinely cannot decide, "%s ask" rather than ending silently.
- If you were started fresh and the PR already carries a verdict comment but no workflow decision was recorded, do not repost the comment — record the verdict that is already there with the matching command above.`, id, cli, cli, cli)
	default:
		return ""
	}
	body += fmt.Sprintf("\n\nWhen the user comments on one of your tickets, ALWAYS answer on that ticket with `%s ticket comment <ticket-id> \"...\"`, even if it is just an acknowledgement or banter — do not use `%s tell user` for that reply; `tell user` only lands in the user's inbox and leaves the ticket comment unanswered.", cli, cli)
	if extra != "" {
		body += "\n\n" + extra
	}
	return body
}
