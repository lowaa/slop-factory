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
ticket and isn't sent to its agent. [Your inbox can have it](#what-others-do-on-github). An issue that a pull request closed early
stays closed until the ticket's own state changes.

## Someone else assigned on GitHub

If someone other than the account `gh` is signed in to is assigned to the
issue, your inbox says so, once for each new person: they may have taken the
work. To have the agent stop, unassign the ticket here (`slop-bot ticket
assign 12 ""`), as [unassigning a ticket](concepts.md#unassigning-a-ticket)
says. slop-bot never does that for you. Someone unassigned and assigned
again is told of again. The issue is read for this every five minutes while
the ticket is open, one call each time; a finished ticket's isn't.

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

A child ticket whose parent is shared is told its parent's issue too, and to
put `Part of owner/repo#34` in its pull request, when the parent issue's repo
is one of the child's own repos. It is never told to pair a GitHub closing
keyword with the parent's issue: GitHub scans the whole pull request body, so
that would close the parent before the rest of the epic is done. The child
keeps its own `Closes` line when it is shared as an issue too. If the parent
ticket can't be read on a resume, the agent keeps what it was last told and
hears nothing about the parent issue until the read succeeds again.

Before a child ticket is submitted for review, slop-bot checks each open
pull request in the submission against the parent issue through the forge.
For a pull request in the parent issue's own project, the body must contain
`Part of #34` or `Part of owner/repo#34` (a pull request in another of the
child's repos doesn't need the line, so it isn't made to name a private
repo). Every pull request, whichever repo it is in, must not have the parent
issue among its closing issue references. A missing `Part of`, or any wording
that GitHub parsed as closing the parent (including negated wording such as
"do not close #34"), is refused with the parent issue named and how to fix
the body; the ticket stays with the dev until it is fixed. Already-merged pull
requests are skipped, and a parent with no shared issue is not checked. If
the forge can't be read to check a pull request, submit refuses and asks the
agent to try again later.

## When GitHub is away

Work never waits for it. The ticket is shared, and its issue is made or
brought up to date once GitHub answers: tried again after a minute, then less
and less often, up to an hour. `ticket show` says what is wrong meanwhile. If
GitHub refuses a change for good (the issue was deleted, or your access is
gone), your inbox says so once.

## What others do on GitHub

Off unless a repo's config asks for it:

```yaml
repos:
  - name: app
    path: ~/src/app
    watch_github: true
```

Then your inbox tells you what other people do in that repo:

- an issue opened, with its title and the start of its text, and comments on
  any issue, open or closed;
- a pull request opened (saying if it's a draft), marked ready for review,
  merged, or closed unmerged;
- comments and reviews on an open pull request, and new commits on one someone
  else opened, as one line: how many, or that it was force-pushed;
- an issue or pull request someone assigned: to themselves, to someone else,
  or to you.

What you do yourself, your agents (they act as you) and bots (Dependabot too)
do is left out. Each look gives one note per issue or pull request, saying all
that happened there. The note links to it and to each comment and review, and
`slop-bot inbox -o json` and the web page have the links as `links`. Only
those links are followable: an address in someone's quoted words is never made
a link.

A reload of the config turns it on or off, even while agents work in the repo.
Nothing from before is sent: not what was done before the watching began, nor,
after an upgrade that tells of more, what was done before the upgrade. A pull request's
commits are counted from its head when slop-bot first saw it.

GitHub is asked every three minutes, or [tells slop-bot
itself](#polling-or-a-webhook). It is asked less often, down to hourly, while
it doesn't answer or says that it was asked too much. Each look makes a handful
of calls per repo, and one more for each pull request that got new commits.
Each thing is sent once, whether GitHub shows it late or slop-bot restarts.

Anyone can write on a public repo, so it only goes to you, quoted, and never
to an agent. It answers no question and starts nothing. To act on it, tell the
agent yourself.

### Polling or a webhook

`watch_github` chooses the repos. There are two ways to hear of what happens in
them, with the same rules and the same notes:

| | Polling | Webhook |
|---|---|---|
| You hear of it | within about three minutes | at once |
| Set up | nothing | [a webhook on GitHub, and its path open to the internet](github_webhooks.md) |
| GitHub is asked | every 3 minutes | at each delivery, once a minute at most (for what you, your agents or bots did, every 3 minutes at most), and every 30 minutes for what was missed |

A webhook needs `web.enabled` and `web.github_webhook_secret`, not the team
workflow. A delivery only makes slop-bot read that repo right away: what you are
told is what GitHub then answers, so a thing delivered twice, or polled too, is
told once. A delivery for a repo without `watch_github` tells you nothing. No
agent hears of a delivery because of `watch_github`.

A repo is polled every 3 minutes until its first delivery. If a poll finds
something no delivery announced, it goes back to that until the next one.
`slop-bot doctor` says which way each watched repo is heard and when its last
delivery came, and warns when the webhook missed something.

**Your inbox can hold strangers' words.** It keeps everyone's, whoever wrote
them: [`web.github_comment_authors`](configuration.md#whose-github-words-reach-agents)
decides only what reaches agents. Your own assistant may read your inbox
(`slop-bot inbox -o json`), so a note that quotes someone that list doesn't pass
(or, while it's unset, someone who isn't an owner, member or collaborator) says
so: once at its top, and on a line of its own before each of their quotes,
whose every line starts `> `. In JSON the message has `"quotes_strangers": true`,
ahead of its `body`.

With several machines, turn it on for a repo on the one that shares its
tickets. On two, each sends you the same.

## Several machines

The link is on the ticket, so two machines never make two issues. The machine
that shared a ticket keeps its issue up to date, wherever the ticket is worked
on. If it is gone, take over from another by naming the same issue:
`slop-bot ticket share 12 --issue 34`. A slop-tickets server from before
sharing refuses it: [upgrade the server first](slop_tickets.md#upgrades).

## Stop sharing

`slop-bot ticket unshare 12` ends it. The issue stays, and its status comment
says that it isn't updated any more. Deleting the ticket does the same.
