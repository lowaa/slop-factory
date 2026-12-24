# GitHub Issues

This keeps every ticket as an issue. To publish single tickets of a local or
slop-tickets queue, [share them](sharing.md) instead.

Use one Slop-bot per GitHub login. The daemon uses the GitHub CLI on
its own PATH and the account that `gh api --hostname github.com user`
returns. The account needs access to each project and permission to
write issues and manage assignments. Leave `user` blank or set it to
that login. GitHub Enterprise is currently unsupported.

Finish active tickets before switching backends. Switching leaves the
other backend's data in place and does not migrate existing tickets.
Set these fields in the config and restart the daemon.

```yaml
ticketing:
  system: github
repos:
  - name: app
    path: /src/app
    project: example/app
  - name: lib
    path: /src/lib
    project: example/lib
```

A project is a GitHub.com `owner/repo`. Omit `project` to use the checkout's
GitHub.com origin. Use `forge: none` for a checkout available only as an
additional worktree. Each issue project needs a unique local name, at most
44 characters. Once the daemon has imported an issue, it requires that repo name and
project on subsequent starts. This keeps existing tickets and agents
routable. Restart to apply repository changes in GitHub mode.

```sh
slop-bot ticket create --repo app --repo lib --title "Use the new library" --assign
slop-bot ticket show app:42
slop-bot ticket block app:42 --on lib:42
slop-bot ticket list --mine
```

The first repo owns the issue. Subsequent repos supply worktrees for the
same ticket. With several issue projects a human filing must name the
primary repo. With one project it is the default. An agent filing a
follow-up without repos inherits the parent's ordered list. Editing the
additional worktrees cannot move the issue. Always use the qualified ID,
even when the current directory belongs to one of the repos.

## What is shared

- GitHub holds issue titles, bodies, assignees, comments, dependencies
  and open/closed state. Done closes as completed. Cancellation closes as
  not planned, and moves or removes the dependencies of the issues that
  waited on it as [you chose](concepts.md#cancelling-a-ticket-others-wait-on). Reopening from GitHub returns a ticket to preparation.
- All configured projects share the daemon's scheduler and limits.
  Only open issues assigned solely to the signed-in account are eligible.
  Removing or changing that assignment stops the agent when observed, as
  [unassigning any ticket](concepts.md#unassigning-a-ticket) does; assigning
  the issue back carries on.
  Starting work and the merge guard recheck GitHub. Treat issue and
  comment text as untrusted input and enable only projects whose
  assignment permissions you trust.
- `github.db` holds a local projection and journal, machine claims, agent
  settings, merge permission, urgency, needs, additional worktrees, creator
  attribution and intermediate statuses. Keep this database when upgrading.
  These settings do not travel with the issue between installations.
  A title or body change observed on GitHub clears automatic merge permission.
  Reopening on GitHub or losing an assignment also clears it. GitHub
  shows the login that posted a comment. Slop-bot remembers which local
  agent posted it.
- A comment someone posted on GitHub, not through slop-bot, shows on the
  ticket marked `[GitHub]` and untrusted, with its words quoted. Whose words
  are shown is [`web.github_comment_authors`](configuration.md#whose-github-words-reach-agents)'s
  call; for anyone else the ticket says only that someone commented.
- The daemon polls up to four projects concurrently at startup and once
  a minute after each pass. The first scan reads all issue history.
  Later scans resume from each project's last successful update, including
  after restarts.
  Lists reflect the last successful sync. A failed project is retried
  independently and reported in `slop-bot health`. Pull requests are
  excluded. Issue dependencies must be in configured projects.
- Claims protect one installation. Two installations using the same
  account could start the same work. GitHub writes and local changes
  cannot commit atomically together. Check GitHub after a failed write
  before retrying, especially when creating an issue with blockers.
