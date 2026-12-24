# GitHub webhooks

`internal/githubhook` receives GitHub webhook deliveries and normalizes them
into a small `Event` for the daemon. They serve the team workflow and tickets
kept as GitHub issues, and, with the workflow on or off, repos with
[`watch_github`](sharing.md#polling-or-a-webhook). A `Poller` sits alongside it as a
backstop for deliveries that never arrive.

## Configuration

```yaml
web:
  enabled: true
  github_webhook_secret: "..."   # shared secret set on the GitHub hook
  github_webhook_path: /hooks/github   # the default
```

- `web.github_webhook_secret` — the HMAC-SHA256 secret configured on the
  repository or organization webhook. Empty means misconfigured: the handler
  answers every request with `500` rather than accept unverified deliveries.
  Keep it in a secret, not the committed config.
- `web.github_webhook_path` — path the handler is mounted on. Point the GitHub
  webhook's Payload URL at `https://<host><path>`.
- When `repos:` has projects configured, only those repos are dispatched;
  deliveries for other repos are acknowledged and dropped. With no projects
  configured, any correctly signed delivery is dispatched. This filter is the
  workflow's: a repo with `watch_github` is heard without `project` too.

## On GitHub

In the repository's Settings, Webhooks, Add webhook:

- **Payload URL:** `https://<host>/hooks/github`, or your
  `web.github_webhook_path` in place of `/hooks/github`, here and below
- **Content type:** `application/json`
- **Secret:** the value of `web.github_webhook_secret`
- **Which events:** "Let me select individual events", then:

| Tick on GitHub | For `watch_github` | For the workflow |
|---|---|---|
| Issues | yes | yes |
| Issue comments | yes | yes |
| Pull requests | yes | yes |
| Pull request reviews | yes | yes |
| Pull request review comments | yes | yes |
| Check runs, Workflow runs, Pushes | no | yes |

With `watch_github`, tick all five: what an unticked one would announce is only
found by the next poll. `slop-bot doctor` shows the last delivery of those five
for each watched repo, once one has come. GitHub's own test `ping` doesn't count.

## Exposing it

GitHub has to reach the webhook from the internet. **The tunnel or proxy must
forward `/hooks/github` and nothing else.** The same port serves the pages and
API that control your agents, with no login unless `web.token` is set. For
example, with Caddy:

```
hooks.example.com {
    handle /hooks/github {
        reverse_proxy 127.0.0.1:7842 {
            header_up Host 127.0.0.1:7842
        }
    }
    respond 404
}
```

The listener refuses a `Host` it doesn't know, so the proxy sends the
listener's own address, as above, unless its name is
`web.external_origin`, which works beside a network address too.
Check from outside that `https://<host>/` and `https://<host>/kanban/` give
`404`. A tunnel that can only forward the whole port isn't suitable.

## Answers

The handler verifies `X-Hub-Signature-256` over the raw body in constant time
before parsing anything, and reads at most 2 MiB.

| Status | Meaning |
|---|---|
| `204` | accepted: queued, already seen, ping, ignored event/action, or unfollowed repo |
| `400` | body is not JSON |
| `401` | `X-Hub-Signature-256` missing or invalid |
| `405` | not a `POST` |
| `413` | body over 2 MiB |
| `500` | no webhook secret configured |
| `503` | 1,000 deliveries are waiting already, or the daemon is stopping |

A delivery is answered before it is acted on: GitHub waits only 10 seconds.
The queue works through one repository at a time. What arrived for it
meanwhile goes together, so its issues are read once, and only its own. A
delivery id already taken is ignored. Deliveries waiting at a shutdown are
lost, which the poll backstop makes up for.

## What agents are told

An event about a ticket's issue or pull request reaches the ticket's live
agent as a notice from slop-bot, marked untrusted. It never counts as the
user's message: it answers no question the agent asked and approves no merge,
even when the user wrote it. Answer agents and approve merges in slop-bot.
A failed check notice is never dropped: if the ticket's agent has ended it
goes to the epic's live lead for a task, and if no lead is live it goes to
the user's inbox. The fallback path is logged, and the notice still answers
no question and leaves approval alone (a new push clears approval). Only
finished runs on the PR's current head notify, once per run (keyed by run
id, so a re-run failing again on the same commit notifies again), and only
required checks when a required-checks list is set; with no list set, or
the list unreadable, every finished failed check notifies and says
required-ness is unknown. If the forge's reads fail, the plain notice is
sent from the event itself instead of dropping the failure.

- **Whose words are passed on:** going by the author of the text (the
  comment, review, issue or pull request), never the event's sender. Without
  [`web.github_comment_authors`](configuration.md#whose-github-words-reach-agents),
  those of the repository's owner, members and collaborators, going by
  GitHub's `author_association`; GitHub may not say that a private member of
  an organization is one, and making the membership public fixes it. With
  it, only those it lists. For anyone else the agent hears only that someone
  wrote there.
- **Which ticket:** the pull request must be exactly the ticket's (owner,
  repository and number). A workflow run, which names only a branch, goes by
  the branch, but never a fork's.
- **Agents' own comments** aren't sent back. slop-bot knows the comments it
  posted itself. Agents end what they post with `gh` with an invisible line,
  `<!-- slop-bot:<agent> -->`, as their briefing asks. Anyone can copy that
  line, so it counts only on text posted under the agents' own login. The
  login alone isn't enough, as it is usually yours too, except for events
  without words, such as a push.

An agent that reads a public issue or pull request for itself still sees
everything written there.

## Events

Each `Event` carries `Delivery`, `Kind`, `Action`, `Repo` (`owner/name`,
lowercased), `Number`, `PRNumber`, `IssueNumber`, `HeadSHA`, `Branch`,
`HeadRepo`, `BaseBranch`, `Merged`, `Actor`, `ActorIsBot`, `Title`, `Body`, `ReviewState`,
`CommentID`, `CommentBody`, `Author`, `Association`, `HTMLURL` and `Timestamp`. Every field may be empty; ids and
numbers are decimal strings.

| `Kind` | Actions |
|---|---|
| `pull_request` | `opened`, `reopened`, `synchronize`, `ready_for_review`, `closed` (`Merged` from `pull_request.merged`), `converted_to_draft`, `review_requested` |
| `pull_request_review` | `submitted`, `edited`, `dismissed` (`ReviewState` from `review.state`) |
| `pull_request_review_comment` | `created`, `edited` |
| `issue_comment` | `created`, `edited`, `deleted` |
| `issues` | `opened`, `edited`, `closed`, `reopened`, `assigned`, `unassigned`, `labeled` |
| `check_run`, `workflow_run` | `completed` — `Title` is the check/workflow name, `Body` its conclusion |
| `push` | any — `Branch` from `ref`, `HeadSHA` from `after` |

`ping` is answered `204`. Any other kind or action is acknowledged `204` and
dropped.

A completed `check_run` or `workflow_run` that failed is acted on on the
pull request's current head commit, once the run has finished. With a
required-checks list (from the forge's required-checks setting or the repo's
`required_checks`), only required checks notify; with no list set, or the
list unreadable, every finished failed check notifies and says
required-ness is unknown, and a failed forge read still sends the plain
notice from the event. The notice is durable-deduped per run id, so
repeated deliveries and a `workflow_run` after its `check_run` do not
notify twice, while a re-run failing again on the same commit notifies
again. Dedup holds only within the `retention.events` window: once a
claim ages past it, the retention sweep deletes it and the next poll
tick or redelivery notifies again (at most once per window, since the
claim is re-created on notify). In-progress and stale-commit runs are ignored. Passing check
notices keep working as before.

## Signing a delivery by hand

The signature is HMAC-SHA256 of the exact request body, hex-encoded, prefixed
with `sha256=`:

```sh
body='{"action":"opened","issue":{"number":1},"repository":{"full_name":"lowaa/slop-factory"},"sender":{"login":"you"}}'
sig="sha256=$(printf '%s' "$body" | openssl dgst -sha256 -hmac "$SECRET" | awk '{print $NF}')"
curl -i -X POST "https://<host>/hooks/github" \
  -H "Content-Type: application/json" \
  -H "X-GitHub-Event: issues" \
  -H "X-GitHub-Delivery: local-test-1" \
  -H "X-Hub-Signature-256: $sig" \
  --data-raw "$body"
```

A `204` means the signature verified; the event was either queued or
deliberately ignored (unknown event, unfollowed repo, `ping`).

## Poll backstop

Webhooks are best-effort: GitHub doesn't send a failed delivery again by
itself, and one that never arrives (our outage, a hook disabled upstream, a
missed event) would go unnoticed. The `Poller` polls the followed repos on an interval, running one
poll immediately on `Start` and then one per interval, using the injected
`clock.Clock` so tests advance a fake clock rather than wait.

```go
p := githubhook.NewPoller(githubhook.PollerOptions{
    Interval: 5 * time.Minute,
    Clock:    clock.Or(nil), // wall clock in production
    Logger:   logger,
    Repos:    followedRepos,
    Tick:     pollAndDispatch,
})
p.Start(ctx)
defer func() { _ = p.Stop(context.WithoutCancel(ctx)) }()
```

A failing `Tick` is logged and polling continues. `Stop` waits for an in-flight
poll to finish (or returns the context's error if the caller gives up waiting,
while the poll still finishes on its own). Because the same event can arrive by
webhook and by poll, dispatchers must be idempotent.
