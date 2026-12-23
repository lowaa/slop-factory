# GitHub webhooks

`internal/githubhook` receives GitHub webhook deliveries and normalizes them
into a small `Event` for the daemon. A `Poller` sits alongside it as a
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
  configured, any correctly signed delivery is dispatched.

The handler verifies `X-Hub-Signature-256` over the raw body in constant time
before parsing anything, and reads at most 2 MiB.

| Status | Meaning |
|---|---|
| `204` | accepted: dispatched, ping, ignored event/action, or unfollowed repo |
| `400` | body is not JSON |
| `401` | `X-Hub-Signature-256` missing or invalid |
| `405` | not a `POST` |
| `413` | body over 2 MiB |
| `500` | no webhook secret configured |

A dispatcher error is logged and the delivery still answers `204`: GitHub
redelivers non-2xx responses, and retrying a payload we already accepted turns
one bug into a loop.

## Events

Each `Event` carries `Delivery`, `Kind`, `Action`, `Repo` (`owner/name`,
lowercased), `Number`, `PRNumber`, `IssueNumber`, `HeadSHA`, `Branch`,
`BaseBranch`, `Merged`, `Actor`, `Title`, `Body`, `ReviewState`, `CommentID`,
`CommentBody`, `HTMLURL` and `Timestamp`. Every field may be empty; ids and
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

A `204` means the signature verified; the event was either dispatched or
deliberately ignored (unknown event, unfollowed repo, `ping`).

## Poll backstop

Webhooks are best-effort: GitHub retries a failed delivery, but a delivery that
never arrives (our outage, a hook disabled upstream, a missed event) would go
unnoticed. The `Poller` polls the followed repos on an interval, running one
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
