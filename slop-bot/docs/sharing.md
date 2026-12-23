# Share a ticket as a GitHub issue

Your tickets are yours alone. To let others follow one, or to have its pull
request close an issue, share it:

```sh
slop-bot ticket share 12
```

It shows exactly what will be published and asks first. `ticket create
--share` files a ticket and shares it. In the [browser](web.md), open the
ticket and use **Share on GitHub**. Nothing is shared unless you ask, and only
you can: an agent can suggest it, no more.

This is for single tickets, with the local store or [a slop-tickets
server](slop_tickets.md). To keep every ticket as an issue, use [GitHub
Issues](github_issues.md) as the ticketing system instead.

## What is published

- A new issue in the ticket's first repo, with its title and description as
  they were shown to you. A later edit of the description isn't published.
- Later changes of the title.
- Whether it is open. A ticket that is done closes the issue as completed, and
  a cancelled one as not planned.
- One short status comment, edited in place: "Being worked on", "Waiting on a
  decision" and so on.

Comments on the ticket, notes, agents and ticket numbers never are. The issue
and its comment are made with `gh`, as the account it is signed in to.

It goes one way. What anyone writes or changes on GitHub never changes the
ticket and isn't sent to its agent. An issue that a pull request closed early
stays closed until the ticket's own state changes.

## What is refused

- A text that names another configured repo that isn't public, a machine, a
  home directory, a private address or a key. The refusal says what it found:
  reword the ticket and share it again. A repo counts as private unless GitHub
  says that it is public. The check knows only names and shapes, so read the
  preview too.
- A ticket whose repo is private, unless you add `--private-repo`. Then
  whoever can read the repo can read the issue.
- A ticket that changed since you were shown it.

A later title that fails the check isn't published. The issue keeps its old
one and your inbox says so.

## Use an issue there is already

```sh
slop-bot ticket share 12 --issue 34
```

The issue keeps its own title and description. If its state differs from the
ticket's, it is closed or reopened, and the preview says so.

## The agent

A shared ticket's agent is told of the issue, and to put `Closes owner/repo#34`
in the pull request that finishes the work.

## When GitHub is away

Work never waits for it. The ticket is shared, and its issue is made or
brought up to date once GitHub answers: tried again after a minute, then less
and less often, up to an hour. `ticket show` says what is wrong meanwhile. If
GitHub refuses a change for good (the issue was deleted, or your access is
gone), your inbox says so once.

## Several machines

The link is on the ticket, so two machines never make two issues. The machine
that shared a ticket keeps its issue up to date, wherever the ticket is worked
on. If it is gone, take over from another by naming the same issue:
`slop-bot ticket share 12 --issue 34`. A slop-tickets server from before
sharing refuses it: [upgrade the server first](slop_tickets.md#upgrades).

## Stop sharing

`slop-bot ticket unshare 12` ends it. The issue stays, and its status comment
says that it isn't updated any more. Deleting the ticket does the same.
