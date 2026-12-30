# Browser interface

The daemon serves the app and its API only when enabled in `slop-bot-config.yaml`.
Web settings take effect on restart. The CLI continues to use its private
Unix socket.

```yaml
web:
  enabled: true
  listen: 127.0.0.1:7842
```

**There is no login by default. Anyone who can reach this port has developer
access.** `web.token` adds [a password](#a-password).
That includes other accounts on the same machine. Keep the default loopback
address on a trusted workstation. For a private development server, use SSH
forwarding with the same local port. Never publish this listener to the
internet. Host and origin checks protect browsers, and cannot authenticate
a client that constructs its own headers.

The address defaults to `127.0.0.1:7842` and accepts a literal IPv4 or
bracketed IPv6 address and a port. Use `[::1]:7842` for IPv6 loopback.
Port zero asks the OS for an available port. Look for the bound address in
the daemon's startup log. A bind failure stops startup. An external IP,
`0.0.0.0` (all IPv4 interfaces) or `[::]` (all IPv6 interfaces) triggers
a startup warning and sets `exposed` even for local clients. Such binds
require separate network access controls. The listener speaks plain HTTP.

## Pages

One listener serves every web page, behind the same Host and Origin
checks:

| Page | Path | There when |
| --- | --- | --- |
| Console | `/manage/` | the binary has the web app built in (not a `cli_only` build) |
| Kanban | `/kanban/` | `web.kanban` is on, as it is by default, and the binary has the page built in |

`/` is the landing page: it lists the pages that are there now, each
with a line on what it is for, and goes straight to the page when there
is only one. Each page links back to it (Console's navigation and the
kanban's header have "All pages") when there is more than one. Changing
`web.kanban` needs a restart.

To work on the kanban, point `web.ui_dir` at a build of it, which is then
served instead of the one in the binary. The daemon checks that folder on
every request, so building or removing the page shows at once.
The browser learns the list from `WebService.ListPages`. A new page is one
`webapi.Page` entry in `Server.Pages`.

The console was at `/` before the landing page. Its links still work:
`/` with a query string (`/?view=attention`, the console's only kind of
link) redirects to `/manage/` with the same query. The installed app keeps
its identity (the manifest's `id` and `start_url` are both still `/`) and
opens on the landing page. The service worker stays at `/worker.js` with
scope `/`, so it updates in place.

## Install and upgrade

Run `slop-bot install --web`, then `slop-bot web open`. On a pre-web
installation run **`slop-bot upgrade-build` first**, before adding any web
settings. The older builder fetches the Go module, including the generated
assets. It needs Go and git only. If you used `--no-restart`, restart the
service after upgrading. Before rolling back to an older version, remove
the new `web` section so the old config parser can read the file.

Run install from the original XDG environment and repeat any `--config`
and `--binary` overrides. The existing systemd user unit or launchd agent
runs the same daemon with its usual login behaviour. The flag adds the
loopback section to a new config or appends it to a pre-web YAML mapping.
If the file cannot safely accept an appended section, edit it by hand.
An existing web section, even one explicitly disabled, is kept. Edit
`web.enabled` and run `slop-bot service restart` to change it.

Install checks the service's private socket for the bound address. Use
`slop-bot health` to check again after a slow start. Both health and
`web open` report the URL and the daemon's config path, including with
port zero. A wildcard opens on the corresponding loopback address.
If the daemon has no web listener, open fails without launching a browser.
On a headless machine use the printed URL with SSH forwarding.

Use the browser's install action on loopback in a supported browser.
The worker caches only exact build-hashed public asset URLs, never HTML,
API responses, drafts, transcripts or files. It waits for all old windows
to close before retiring its previous cache. The app requires a running
daemon. Plain HTTP on a network address supports the shell and API but
does not provide a secure context for service workers or installation.

## Operating an upgraded installation

Before upgrading, check `slop-bot service status`, `slop-bot health` and
`slop-bot status`. Let active turns finish and hand terminals back. Save
drafts outside the browser if you need them after a reload. Back up the
config, data and state directories together with the daemon stopped.
Include the object payloads and transcript files. Keep backups private.

After the [source upgrade](cli.md#setup-and-health), check health
again, open the reported URL and compare the active tickets with the CLI.
Open an existing conversation and retrieve a known revision with
`slop-bot artifact get <id> --output <new-file>`. The worker can be gone
and newer versions can exist. Use the revision ID from the review.
Close old app windows before checking the upgraded shell.

Review `slop-bot retention preview` and **Settings → Local data retention**
before enabling automatic cleanup. The default is 90 days. Explicit
legacy windows can extend it and zero keeps linked records indefinitely.
See [migration and holds](concepts.md#upgrading). Preview again after
restart. Disabling web access leaves an enabled cleanup schedule running.

### Troubleshooting

| Symptom | What to check |
| --- | --- |
| CLI works but the browser cannot connect | Read the active config path and bound port from health. Check that the binary includes the shell. Run `slop-bot doctor` from the original service environment. For a bind failure free the port or choose a different loopback port. |
| UI loads but commands or files fail | Check the gateway session, external origin and forwarded headers on API **and** media requests. Verify that a requested revision belongs to the ticket and survived retention. |
| Updates arrive in bursts or stop | Check stream buffering and idle timeouts. Return the tab to the foreground. Compare with `slop-bot status` before retrying a decision with an unknown outcome. |
| Watch works but control fails | Check driver support and the current lease holder. Check that the gateway passes the upgrade and WebSocket subprotocol. Reconnect from the UI for a fresh offer. Avoid repeating unconfirmed keystrokes. |
| Install or speech controls are unavailable | Verify the secure context, browser support, microphone permission and speech consent. Keep keyboard input available. |

### Rollback

For a browser-only problem, turn off `web.enabled`, restart the service
and verify the CLI still reports the expected tickets and no web address.
To revert the build, stop new work and preserve a current backup. Restore
the previous compatible config and use the rollback command printed by
`upgrade-build`. Restore the binary **and** its matching database snapshots.
Later database writes stay in the rolled-back files. The snapshots omit
object bytes, so recover missing payloads from the matching backup before
resuming work. Verify health and ticket history again. A second upgrade
can replace the previous snapshots.

## Remote access

**Anyone who can reach the backend can act as the developer.** HTTPS
encrypts traffic and authenticates the server. An ordinary server
certificate alone places no restriction on who connects. The exposure
warning reports the daemon's bind address only. A loopback listener behind
a public proxy can grant developer access without showing that warning.

Keep the CLI control socket, credentials and runtime directory private.
Never forward them or give a browser a CLI token. The web listener is TCP
only. A restricted web Unix socket is deferred. Use the packaged daemon
for deployment and keep Vite and Storybook local.

### Personal workstation or SSH

Use the default configuration above on a machine where you trust every
local account. Open `http://127.0.0.1:7842/`. For a trusted single-user
server, leave the same config there and run this on your computer.

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:7842:127.0.0.1:7842 dev.example.test
```

Replace the example name with your SSH destination. Verify its host key.
After the forward succeeds, open the same loopback URL on your computer.
Keep both port numbers equal so browser Host and Origin match the server.
Other accounts on either machine may connect. Stop SSH to close the
forward. A phone's localhost points to the phone.

### Phone over a private VPN

Restrict access to the developer's approved devices first. Check for wider
grants, including other VPN members, LAN peers and IPv6 routes. Prefer
trusted HTTPS on a dedicated name. Keep the backend private on loopback.

For [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve),
enable tailnet HTTPS certificates and restrict TCP 443 on the target to
the approved devices. Use the node's full HTTPS name in place of the
fictitious name below.

```yaml
web:
  enabled: true
  listen: 127.0.0.1:7842
  external_origin: https://desk.example.test
```

Restart the daemon. On the same host, use
[`tailscale serve http://127.0.0.1:7842`](https://tailscale.com/docs/reference/tailscale-cli/serve)
for a foreground HTTPS proxy at the root. Check the displayed URL matches
the configured origin and open that URL on the phone. Stop the foreground
command after testing. Keep Funnel disabled. Never publish the backend
port. Serve still requires a trusted host because local processes can
connect directly.

For **direct VPN IP** access without a proxy, restrict the backend port
to approved devices on the VPN interface before binding. Replace the
documentation address in `web.listen: 192.0.2.1:7842` with the machine's
own VPN IP, leave `web.external_origin` unset and restart. Open
`http://192.0.2.1:7842/` with the same substitution. Expect a developer
access warning. The shell and Connect API can work, but a VPN does not
turn HTTP on a network IP into a
[secure context](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Secure_Contexts).
Expect no service worker, [PWA installation](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Guides/Making_PWAs_installable)
or [microphone capture](https://developer.mozilla.org/en-US/docs/Web/API/MediaDevices/getUserMedia).

### HTTPS and the network address together

Browsers give a page the microphone only over HTTPS. To have that and keep
the plain address on your own network, let one daemon answer both:

```yaml
web:
  enabled: true
  listen: 0.0.0.0:7842
  external_origin: https://desk.example.test
  allow_direct_access: true
```

**The network address goes round the HTTPS gateway and any sign-in it does.**
Anyone who can reach the port has developer access, unless you set
[`web.token`](#a-password), which covers both addresses. The daemon says so
once as it starts. Without `web.allow_direct_access` it refuses to start with
these two settings. Let a firewall admit only your own network to the port,
and never forward it from the router.

With Tailscale Serve as the gateway, on the daemon's machine:

1. Turn on MagicDNS and HTTPS certificates for the tailnet. This publishes the
   machine's full name in the public certificate log.
2. Once, let your own account manage Serve: `sudo tailscale set --operator=$USER`.
3. `tailscale serve --bg http://127.0.0.1:7842`. With `--bg` it keeps running
   after the command ends and comes back after a reboot. `tailscale serve
   status` shows the address: put exactly that in `web.external_origin`,
   without a trailing slash, and restart the daemon.
4. `slop-bot health` and `slop-bot doctor` list both addresses.

| From | Open | Microphone, installation |
| --- | --- | --- |
| a phone with Tailscale on, anywhere | `https://desk.example.test/` | yes |
| a computer on the same Wi-Fi, with Tailscale on | `https://desk.example.test/` | yes |
| any device on the same Wi-Fi, without Tailscale | `http://192.0.2.1:7842/`, with the machine's own address | no |

Everyone the tailnet's access rules let reach this machine on port 443 can
use the HTTPS address, people it is shared with included: check those rules.
Keep Funnel off (`tailscale funnel status`), as it would open Console to the
internet. `tailscale serve --https=443 off` stops serving it.

Each address is a site of its own. A page opened on one can't call the other,
and settings the browser keeps, such as the theme, are kept for each.

### A password

`web.token` in the config (a long random one: `openssl rand -hex 32`) is
needed for every page, file and call on the port, except the GitHub webhook,
which checks its own signature. Restart the daemon after setting it. The
browser asks for a name and password: any name, and the token. Scripts send
`Authorization: Bearer <token>`, or the same as a Basic password.

It is one shared password, sent with every request: over plain HTTP anyone on
the way can read it. It doesn't replace restricting who can reach the port.
Safari may not send it when opening a worker's terminal.

An agent's own token is good for nothing on this port: agents call the daemon
over its socket.

### Authenticated gateway

On shared infrastructure, put the daemon and gateway in a dedicated VM
with no other untrusted accounts. Use the loopback configuration above
with the gateway's HTTPS name. Allow inbound traffic only to the gateway.
Other users on a shared host can bypass a proxy if the backend listens on
that host's loopback. Check direct access from a separate account as well
as from the network. Never expose an unauthenticated backend to the internet.

- Authenticate and authorise the developer before forwarding **every**
  request, including HTML, assets, manifest, worker, API, media and
  WebSocket upgrades. Check session expiry and revocation. Keep gateway
  credentials at the edge and out of request logs and URLs.
- Serve at `/` with a trusted certificate. Preserve the exact browser Host
  (HTTP/2 authority), Origin and fetch metadata. Strip client-supplied
  proxy identity headers. A 403 on valid calls often means the proxy
  replaced Host with the backend address or dropped Origin.
- Preserve Connect headers and request bodies. Disable response buffering
  for streams, allow idle gaps longer than the five-second checkpoints
  and pass upgrades through. Preserve Content-Length on uploads and Range
  and 206 responses for seeking. Respect no-store and avoid caching private
  data or pinning HTML and `/worker.js` across upgrades.

### Real-phone verification

Use an isolated installation with synthetic data and scripted workers.
Record build, device, OS, browser, deployment and pass/fail per step.
Mark unavailable features untested for integrated acceptance. Keep these
results separate from [browser emulation](../web-console/README.md#remote-browser-tests).

- [ ] On an approved phone check the full HTTPS name, certificate chain and
      expiry with no warning or exception. Confirm **Connected** and a
      fresh dashboard. Verify the access policy again from outside the VPN.
- [ ] Install from the browser menu or use Safari's
      [Add to Home Screen](https://support.apple.com/guide/iphone/iph42ab2f3a7/ios)
      with Open as Web App. Launch from the icon, authenticate if required,
      and check navigation and readable light and dark layouts.
- [ ] Start a live worker. Check incremental updates. Switch networks,
      background the app, then restore access and reopen. Verify the worker
      continued, updates resume without gaps or duplicates and retry works.
- [ ] Review speech processing disclosure. Deny the microphone once, then
      allow it. Dictate a synthetic draft, verify it was not sent, play
      back a response and interrupt it. Confirm capture stops on exit.
- [ ] Attach to a scripted terminal, type and resize. Drop the connection
      and verify lease recovery and continued work after reconnect.
- [ ] Upload a test clip, preview, seek and download it. Check the content
      matches. Upgrade the test build, close all windows and relaunch.
      Verify the new version and only hashed assets in the worker cache.
- [ ] From an unauthorised device and a signed-out session try the shell,
      worker, a Connect POST, a known file URL and terminal upgrade. Expect
      network denial or a gateway challenge with no app data or upgrade.
      Try the backend port directly over each reachable address. It must
      be unreachable behind a gateway. A backend 403 still means it is
      reachable. Stop exposure if any denial fails.

## Distribution

From the repository root, `go build -trimpath -o /path/to/slop-bot
./slop-bot/cmd/slop-bot` includes the checked-in Vite output: the console's
in `slop-bot/internal/webapi/dist` and the kanban's in
`slop-bot/internal/webapi/kanban_dist`. Use `-tags cli_only` to omit both
for API-only development. Both builds work without Node. After changing
a page, run `npm ci` and `npm run package -w slop-bot/web-console` (or
`-w slop-bot/web-kanban`), then commit the generated directory with the
source. Each page's `test.sh` compares a fresh build to its directory. See the [frontend guide](../web-console/README.md)
for hot reload and the isolated browser and upgrade tests.

The daemon gzips each of the console's static files the first time a browser
that accepts gzip asks for it, and keeps the result until it stops. Compressed
copies aren't committed: Git can't shrink them, so every repackaging would add
them to the repository for good. The HTML pages are sent plain, as they carry
a nonce and differ by request, and so is everything from the API.

## Development without Node

From `slop-bot/`, run a fresh daemon with local SQLite, an empty workspace
and a separate port. The restricted PATH keeps the normal tmux server and
real harnesses out of this smoke test. No Node installation is needed.

```sh
dev=$(mktemp -d)
go build -o "$dev/slop-bot" ./cmd/slop-bot
mkdir -m 700 "$dev/run" "$dev/bin"
ln -s "$(command -v git)" "$dev/bin/git"
printf '%s\n' 'web: {enabled: true, listen: "127.0.0.1:17842"}' > "$dev/config.yaml"
env -i HOME="$dev" PATH="$dev/bin" XDG_RUNTIME_DIR="$dev/run" \
  "$dev/slop-bot" --config "$dev/config.yaml" daemon
```

After the daemon reports ready, run this from a second terminal.
Stop the foreground daemon with Ctrl-C when finished.

```sh
base=http://127.0.0.1:17842
curl --fail-with-body -H "Origin: $base" -H 'Connect-Protocol-Version: 1' \
  -H 'Content-Type: application/json' -d '{}' \
  "$base/api/slopbot.web.v1.WebService/GetCapabilities"
```

## Integration contract

- `/api/` is the Connect base. `slopbot.web.v1.WebService/GetCapabilities`
  returns `healthy` (the CLI's ticket feed health) and `exposed` (the bind
  warning) and `voice_address` (Slop Voice for the address the request came
  to). Protobuf JSON omits false values. Feed errors, process details,
  paths and credentials stay private. No CLI routes are mounted here.
- `/media/` serves binary HTTP and `/terminal/` serves worker terminal WebSockets.
- Use same-origin POST with `Connect-Protocol-Version: 1`. Host must be the
  destination IP and port, or `localhost` with the same port on loopback.
  Omit the default HTTP port. Optional `web.external_origin`
  adds one HTTPS origin with a lowercase ASCII DNS name and optional
  non-default port. Omit `:443`, paths, trailing slash and credentials.
  The proxy must preserve that authority. Each Host accepts only its
  matching Origin, including scheme and port. Local HTTP still works.
  If sent, `Sec-Fetch-Site` must be `same-origin`. On paths that need no
  Origin (pages, the kanban's too) it may also be `none`, or anything on
  a link followed to them. There is no CORS or
  forwarded-header trust. A development proxy must validate its own Host
  and Origin before translating both to the backend origin.
- RPCs have a 64 KiB request limit on the wire and after decompression.
  The server allows 5 seconds for headers, 10 for the request, 15 for the
  response and 60 between requests. Streams renew the 15 second write
  deadline and send at most 32 items per batch. Each follower waits for
  the write before reading more events. Disconnects cancel only that read.
  A command is given up after 30 seconds, but one that files a ticket or
  comments on one has a minute to finish, whoever has left. A daemon that stops ends its streams
  with `unavailable`, and the page follows again.
  All RPC responses use `Cache-Control: no-store`.

## Worker terminals

Open **Watch** and choose a worker. Watching and closing the transcript
do not take control. **Message** shares the draft and ordinary delivery
action with Needs attention. Use **Join live** for a running terminal or
**Take control** for a handover after the current turn. You can cancel
while waiting. Another tab or CLI can hold control, including while a
handover is pending. Drivers without a usable terminal still support Watch.

In the terminal, **Keyboard** focuses the screen. Tab moves between
controls. Use the **Tab** button to send a tab. For mobile keyboards,
composed text or paste, use **Type or paste**. Review a single line of
up to 16 KiB before sending. Control characters and directional overrides
are rejected. Even without Enter, individual keys can trigger actions.
**Detach and hand back** closes the terminal and reports the outcome.
After a disconnect, check who holds control and choose **Reconnect** to
start a fresh attachment. Input and unsent terminal text are discarded.

### Browser transport

Call `GetTerminal({agent})` with a worker ID. A ticket number cannot select a
worker. The response gives the agent's `state`, a `holder` of `cli`, `web`
or empty, and the available `mode`. An empty mode means attachment is
unavailable. A pending handover also excludes other attaches.

1. After the user chooses to attach, repeat the call with `prepare: true`.
   When available, `protocol` authorises one WebSocket upgrade for that
   origin, worker and conversation within 30 seconds. Preparation takes
   no lease. Keep the protocol in memory and out of URLs and logs.
2. Open `new WebSocket("/terminal/" + encodeURIComponent(agent), protocol)`
   and set `binaryType = "arraybuffer"`. The same Host, Origin and fetch
   metadata checks apply. Only this socket controls the resulting lease.
3. Read text messages as JSON. After `{"state":"attaching"}`, wait for
   `attached` before sending input. A `join` connects to the running TUI.
   A `handover` waits for the turn to finish, including any permission
   decisions, then resumes that conversation in its harness TUI. A stale
   selection or competing attach can yield `refused`.
4. Binary frames carry terminal bytes in either direction, up to 16 KiB
   per message. Send text `{"cols":100,"rows":30}` to resize. Each value
   must be 1 through 500. The initial size is 80 by 24. Invalid input,
   more than eight queued input frames, a blocked write (five seconds)
   or an unanswered WebSocket ping ends the attachment.
5. Send the literal text `detach`, quit the TUI or use CLI `slop-bot detach`.
   The final JSON state is `detached` or `failed`, with the hand-back
   `result` when known (`resumed`, `finished` or `ended`). A lost connection
   also hands back control. During daemon shutdown (`stopping`), the
   daemon closes its PTY and the next daemon recovers the worker on lease
   expiry. Refresh the lookup after a disconnect. Never replay input.

The server selects the launch command and holds the worker credentials.
A live join uses a read-only tmux client for display and forwards input
directly to the selected pane. The terminal shows the harness's own
unfiltered output. Treat it as private, untrusted content. Disable terminal
clipboard access and automatic link handling. Do not cache or log the bytes.

## Read and follow

Use the generated `WebService` with Connect transport at `/api`. Times are
UTC RFC 3339, with an empty string for unknown times. Keep 64-bit IDs,
positions and sequences as bigint in TypeScript. Protobuf JSON encodes
them as strings. The synthetic JSON in `webapi/fixtures/` works with
`fromJson(GetDashboardResponseSchema, fixture)` and the corresponding
response schema for each method. Fixture cursors are for mocked streams.

- `GetDashboard({})` lists live agents, every nonterminal ticket in
  creation order, the ten most recently updated done tickets, open debt,
  audits, harnesses and capacity. Tick elapsed times from `asOf` locally.
  Join agents to tickets by ID. Open questions have stable IDs and a
  permission flag. Unread messages exclude asks, which appear separately.
  `host` is set while the user has the host cordoned or drained; an agent's
  `drain` says how far a drain has got with it.
  `attention` is what waits on the user's decision, the daemon's own list
  and count, which `slop-bot status` shows too. Beside them, and not in the
  count, are the `unread` messages with their `unreadCount`, and `putOff`,
  the agent-filed tickets the user said "not now" to (the reason is the
  ticket's `putOffReason`). Render its items, rather than counting
  the lists: each names its details by ID (a question by `ask`, a ticket in
  the queue, an agent, unread messages by `messageIds`). A failing check
  (`doctor`) is in no list, so its item carries `check` and `text`.
  No read acknowledges messages, answers questions or refreshes a forge.
- `ListTickets({statuses, pageSize, pageToken})` pages forward in creation
  order. Empty statuses include all tickets. Pass `nextPageToken` with the
  same filters until empty. Ticket and transcript pages default to 50
  items and accept up to 100.
- `GetTicket({id})` adds body, comments, dependencies both ways, linked
  debt, run history with recorded branch names, live progress and questions.
  The summary's `blockedBy` contains open blockers. `allBlockers` includes
  resolved dependencies too.
- Start `FollowActivity({after: snapshot.cursor})` from either snapshot.
  The cursor is sampled **before** reading the views. A concurrent event
  may already be reflected in a snapshot. Use batches to invalidate and
  refetch views, coalescing refreshes on busy streams. The first checkpoint
  confirms the starting sequence. Subsequent idle checkpoints (five
  seconds) also invalidate the views since queue edits and limit changes
  can happen outside the log. Save the cursor after applying a batch,
  deduplicate activity by sequence and resume strictly after that cursor.
  Keep it separate from cursors on subsequent snapshot refreshes.
- `GetTranscript({agent})` returns the newest page in ascending position
  order. Use a run's agent ID, even after the ticket moves. Prepend pages
  by passing `older` as `before` until absent. Keep the newest page's
  cursor for `FollowTranscript({after: cursor})`. Save each batch's cursor
  after rendering, ignoring duplicate positions for that agent. Empty
  checkpoints do not add lines. An ended agent sends a final batch with
  `ended` set. An absent transcript starts empty.
- Reconnect with the last applied cursor after transport loss or daemon
  restart. On `out_of_range` discard stale state and restart from a new
  snapshot. A missing ticket or agent returns `not_found`. Cancel the
  stream when leaving a view.

The browser gets event metadata, selected state and tool names, and up to
16 KiB per transcript message or tool result. Launch specifications, tool
arguments, process environments, local worktree paths
and raw error details stay server-side. Credential patterns in display
text are masked. Free-form conversation content can still be private and
filtering cannot identify arbitrary secrets. Treat text as untrusted and
keep the whole API behind the developer access boundary.

## Regenerate bindings

From `slop-bot/`, edit the protos in `webapi/proto/slopbot/web/v1/`, then run

```sh
npm --prefix webapi ci --ignore-scripts
npm --prefix webapi run generate
git diff -- internal/webapi/gen webapi/gen
```

Before packaging the frontend, move the standalone `webapi/node_modules`
out of the worktree. Otherwise Vite resolves a second Protobuf runtime
from the generated bindings and the bundle differs from a clean build.

The standalone lockfile pins Buf and protoc-gen-es. `webapi/buf.gen.yaml`
pins both Go plugins. Commit the generated Go messages and Connect handlers
in `internal/webapi/gen/` and the TypeScript messages and service descriptor
in `webapi/gen/`. A Connect-ES client uses the generated `WebService`
descriptor with base URL `/api`. Go builds and tests use the checked-in files.

## The kanban's calls

The kanban calls `slopbot.v1`, the API that the CLI uses over the daemon's
socket, on the same `/api` and under the same browser checks. Only the calls
the page makes are served there (`kanbanCalls` in `internal/daemon/web.go`):
the rest of that API can't be reached from a browser. They act as you. An
upload may be 12 MiB and take five minutes. A followed transcript is one
Connect stream, which the page resumes after the last entry it has when the
stream is lost.

Images in tickets are at `/v1/attachments/<id>`, which the tickets link to.

## Inbox commands

The browser adapter calls the following Go methods with a valid user
principal and a `state.UserMessage` containing the exact agent ID, text or
files and a fresh request ID for each user action. These methods add no routes.

- `Manager.SendMessage(ctx, user, message)` sends text or files. Even "merge" or
  "allow" is just text. Use the separate permission, discussion and merge
  operations for those decisions.
- `Manager.AnswerQuestion(ctx, user, message, askID)` closes one ordinary
  open question from that agent. The reply identifies the question for
  the worker. CLI `tell` still answers all ordinary open questions.

Both return the queued message ID. Reuse the same request ID and identical
input after a lost response, including across a restart. SQLite commits the
receipt, message and any question closure together. A retry returns the
same ID without another delivery notification. Receipts expire when the
delivered message is pruned. A changed request under the same key, stale
target, permission ask or competing answer returns `state.ErrConflict`.
Refresh the inbox before acting again.

Delivery uses the normal steer or next turn. After that turn the worker
waits again if other asks are still open.

## Needs attention

The Attention view uses developer-only commands on the generated WebService.
They require the same origin checks as reads. The server supplies the user
identity. No command accepts a principal or delegates a decision to a model.

- SendMessage takes an exact agent ID and text or files. AnswerQuestion also
  takes an open ordinary ask ID. Both return the durable message ID. A queue
  receipt confirms submission, not that a worker has read the message.
- GetPermission takes the ask ID and agent ID. This on-demand preview is the
  sole browser view of a permission call. A matching worktree substitutes
  its repository and branch for the local directory. Sensitive, oversized or
  unsafe calls have no preview. DecidePermission requires the same IDs and
  an explicit allow boolean. Only denial is available without a safe preview.
  The harness must still hold the individual request.
- GetTicket supplies the discussion text. ResolveDiscussion posts the
  resolution and reopens the ticket conditional on its discussion status
  and version. Ordinary questions remain open.
- EditTicket's `putOff` puts an agent-filed ticket off, with an optional
  reason, or brings it back. It takes the ticket's version, so a repeat of
  one that got through is refused as changed.
- ApproveMerge requires the ticket ID and version, agent ID, and the exact
  waiting_merge snapshot (since and waitId). The receipt, grant and
  go-ahead message commit together. As with CLI approval, the grant lasts
  until the ticket ends, including a change of worker, and covers the pull
  requests shown to be the ticket's when it was given, which its message
  names; given while none was linked, it covers any shown to be the
  ticket's ([merge guard](merge_guard.md)).

Give every command a fresh requestId of at most 128 bytes. Retry an
unconfirmed submission with the same ID and identical payload. A confirmed
retry works after daemon restart without repeating the effect. For
failed_precondition refresh the dashboard and ticket before acting again.
Permission and ticket backends cannot share a transaction with state.db.
A crash after reserving the ID but before confirming an external result
leaves the outcome unknown. Check the current state before making another
decision. A retry cannot reissue that external action.
Decision receipts retain a payload digest, target IDs, timestamp and outcome.
Confirmed and stale decisions expire with their linked history. Pending
decisions hold the ticket. Opaque request keys prevent replay after expiry.

The browser holds drafts and retries in memory for the lifetime of the tab.
Opening a ticket preserves the attention item in the item query parameter
for a later conversation link. It carries identifiers only. Never use
navigation parameters to grant permission or as proof of a decision.

## Attachments and artifacts

Use the generated `slopbot.web.v1.MediaService` with the same Connect
transport and origin rules as `WebService`. `ListMedia` returns up to 50
items in publication order. Pass `nextAfterId` as `afterId` until empty.
`GetMedia` takes the exact revision UUID. Both take a `ticket` field.
Leave it empty for the developer's private attachments. Supply the exact
ticket for worker publications. A mismatched scope looks like a missing
item. Keep the ID and ticket together for feedback, even when a newer
revision of the same series appears.

POST a File or Blob to `/media/attachments` as `application/octet-stream`
with `X-File-Name: <encodeURIComponent(name)>` (1–256 UTF-8 bytes before
encoding). Let the browser set Content-Length. Chunked requests are refused.
HTTP 201 returns a protobuf JSON `Media` with a safe display name. Each
upload gets a new ID, even for identical names. Check the list after an
ambiguous disconnect before retrying. HTTP 413 covers both the per-file
limit and the shared storage quota. Transfers have a five-minute deadline.
The developer can also use CLI `artifact show` and `artifact get` by ID.

GET or HEAD either `/media/attachments/{id}/content` or
`/media/tickets/{ticket}/{id}/content`. Escape each path segment. Single
byte ranges support seeking, and a late range costs no more than an early
one. Replace `content` with `download` to force a binary attachment. Only
recognized raster image, audio and video signatures are eligible for inline
playback. Other bytes,
including HTML, SVG and Markdown, always use a binary attachment. Fetch
text as data for a safe renderer. Never insert raw markup or navigate to an
active blob URL on this origin. No preview files are required.

Use the exact browser Origin for all transfers. A GET or HEAD without
Origin needs `Sec-Fetch-Site: same-origin` or, where a browser leaves that
out (plain HTTP to a network address), a `Referer` on the same address. Keep URLs free of query
parameters, names and credentials. Responses are private and must stay
out of service worker caches.

## File inputs

Pass up to eight ordered `artifacts` to `SendPrompt`, `SendMessage` or
`AnswerQuestion`. Each entry has `revisionId` (the exact Media ID) and
`ticket` (empty for private uploads). A file alone is enough. Retry with
the same text, ordered IDs, tickets, request ID and target. Use a new
request ID to give the same input to a selected worker. Sharing with one
worker does not make a private upload available through the agent CLI.

A global chat accepts any explicitly selected developer input. A repository
chat accepts worker publications only from that repository. A ticket chat
or worker accepts publications only from its ticket. Mismatches look like
missing versions. Delivery rechecks the scope and reads only the object
store. Never pass filenames, paths or URLs as references.

`GetChatOptions` reports `nativeImages` and `toolFiles` per adapter.
Chat history and worker receipts include the server-selected `delivery`
for each input at acceptance. The driver can change on handover, so the
daemon selects the route again at delivery. A receipt does not guarantee
the model understood the file.

- `native` sends detected PNG, JPEG or WebP up to 4 MiB as typed images
  to Codex, Claude Code or pi over RPC.
- `staged` gives a tool-capable driver a read-only copy, including for
  video and unknown formats. A tool and its permissions are still needed.
- `unsupported` reports the limitation and sends no file content. TUI
  drivers with inbox pointers use this route.

Copies live under daemon state, outside ticket checkouts. Each chat run
releases its copies after stopping. Workers keep theirs through parking,
terminal hand-back and daemon restart until the worker ends. Startup
clears abandoned copies under the instance lock. File modes protect
against accidental edits. Developer tools still have host permissions.

On resume or continuation, new inputs come first. Earlier distinct files
fill the remaining slots up to eight. Unavailable history is marked in
the prompt. Worker moves carry the eight most recent distinct references.
Worker batches preserve message order and leave excess inputs queued.
Cancelled chat follow-ups stay in history without becoming future inputs.
Queued worker messages move intact to a same-ticket successor.

For retention, both conversations.db and state.db expose a
`file_references` view over retained messages, keyed by `revision_id`.
Check both before collecting an object, including queued messages. The chat view names the conversation and the worker view records
the recipient, original request agent and destination ticket separately
from the publication ticket.

## Orchestrator conversations

Use the generated `slopbot.web.v1.ChatService` at the same Connect base.
Anyone with access to this listener can run a model with the developer's
tools and permissions. **Management mode is guidance only.** Show this
before mode selection. Scope sets initial context and directory, without
confining the model to a checkout.

- `GetChatOptions` lists configured harnesses and repositories. A harness
  is available when its configured driver supports direct RPC sessions.
  Startup can still fail, for example if the binary or model is missing.
  Empty efforts mean model-specific or unchecked levels.
- `CreateChat` needs a request ID, title (1–512 bytes) and scope. Use
  `global` with no target, `repository` with the configured name, or
  `ticket` with the canonical ticket ID. Settings default to the configured
  harness, its model, default effort and `developer` mode. Select
  `management` for coordination. An empty repository uses the workspace
  root or the scope's repository. A ticket can select one of its repositories
  and set `ticketWorktree` to use an existing registered checkout.
  The server resolves and validates paths at selection and launch.
  `unnamed` says that the title only stands in for a name.
- `UpdateChat` patches title, pin and archive independently. Settings,
  when supplied, replace the selection. Settings and archive changes
  require an idle session. Switching directory or harness clears native
  resume. Unarchive to resume. History stays readable even if the
  workspace or harness disappears. Any new title ends `unnamed`. With
  `ifUnnamed`, a chat that has a name by then is left as it is, which is a
  failed precondition.
- `ListChats` accepts an optional exact scope (omit for all scopes), archive state, optional pinned filter
  and literal title or message search (up to 1024 bytes). Pass the opaque
  next page token with the same filters. Results are newest creation first.
  `GetChat` returns the newest messages in reading order. Prepend older
  pages with `before: older` until zero. Both default to 50 and cap at 100.
- Start `FollowChat` with the chat ID and the newest page's cursor as
  `after`. Apply messages by ID, then save the batch cursor per chat.
  Gaps are normal. Checkpoints include current settings, live status,
  active turn and pending prompt IDs, even when there are no messages.
  Follow stays open across idle periods. Resume after transport loss or
  daemon restart. On `out_of_range` replace local state with a fresh
  snapshot. Leaving the view cancels only the subscription.
- Choose a fresh request ID (1–128 ASCII letters, digits, underscores or
  hyphens, preferably a UUID) per creation and per prompt within a chat.
  Retry the same input after a lost response. A creation returns the
  current chat, a prompt returns the committed message ID. Different
  content under the same key returns `already_exists`. A receipt records
  acceptance. Check the stream for delivery progress and failure notices.
- `SendPrompt` with action `SEND` starts a new chat turn or resumes its
  native session. For a nonempty idle history with no `nativeResume`,
  offer a new chat or explicit `CONTINUE` with a fresh key. This starts a
  fresh native session with a bounded excerpt of saved history. Never
  automatically continue a failed turn. Provider-side actions may already
  have occurred.
- Supply the observed `turnId` for `STEER`, `QUEUE` and `StopTurn`.
  `JOIN` names the prompt it adds to, running or queued, and takes text only.
  With a queued prompt it is sent along. A running turn is given it at once if
  the harness has shown that it reports what its model reads (Codex and Claude
  Code). Otherwise, or if the turn ends first, it is the next turn, under its
  own message ID and ahead of queued prompts. It is listed in `queued` until
  then. Once the named turn is over it is refused with `failed_precondition`.
  A steer is best effort, available only during `canSteer`. It may expire
  at the boundary. A failed driver handoff leaves the steer and a system
  notice in history. Retrying the same key checks that receipt and cannot
  redirect the text to a later turn. A queued prompt starts in FIFO order after success,
  with its own message ID as the new turn ID. Replies carry that ID.
  Stop, failure and daemon restart cancel remaining follow-ups and leave
  the accepted messages in history. Check for partial work before retrying.
  Refresh on `failed_precondition`. A full pool or queue returns
  `resource_exhausted` before acceptance.
- Treat all display content as untrusted. Only tool names and progress,
  user-visible text and generic notices are streamed. Native identifiers,
  executable arguments and environments stay private. See [File inputs](#file-inputs)
  for the scope and delivery fields in history.

## Speech in conversations

Typing works with speech closed. In global, repository or ticket chat, open
**Speech** and check the browser processing disclosures. The browser may
send audio and playback text off device. Slop-bot receives text and keeps
no recordings. For private work, leave speech closed. Filtering skips tool
entries, code blocks and likely credentials, but cannot identify every
sensitive phrase. Full replies keep the same filters. Automatic playback
and announcements of increases in the attention count are optional.

- **Dictate** appends one utterance. Edit the draft and choose **Review
  message**. Enter and steering are unavailable for a dictated draft.
  Clear it to start again with ordinary text.
- **Hands-free** alternates listening and playback. Say “status” for a
  local summary, “read reply” for the latest assistant response, or
  “read decision” in a question discussion. With a blank draft, say
  “message” followed by a prompt. Confirming it enables automatic reply
  playback. Use **Interrupt and listen** during playback. Say “cancel”
  while listening or use **Stop hands-free**. Closing speech, switching
  conversations, losing connectivity or leaving the page ends the cycle.
  Stopping speech leaves the worker and chat turn running.
- To answer an ordinary question, open **Review answer** in the discussion.
  Open speech there and dictate, or say “answer” followed by the response
  in hands-free mode. Bare letters, “hey” and “confirm” cannot choose an
  option. Review checks the question again. Cancelling the readback
  leaves the draft editable. Leaving answer review discards the spoken
  overlay and keeps any prior typed draft.

Both harness modes have full developer access. A spoken draft always needs
an explicit on-screen confirmation for its target and action. Playback
must finish first when enabled. Muted, unsupported or filtered readbacks
require reading the exact proposal on screen. To recover from playback
failure, cancel review and mute before reviewing again. Editing or changing
the target invalidates the review. Voice cannot grant permission, approve
a merge or resolve a discussion.

## Voice

Hold a button on your phone or talk hands-free, and hear the agent's reply.
It needs [Slop Voice](../../slop-voice/README.md), which runs beside the
daemon and is where speech is turned into text and back. Nothing said goes to
the browser's maker, unlike with [Speech](#speech-in-conversations), which
stays as it was.

Say where Slop Voice is for each address you open Console at, and restart the
daemon:

```yaml
web:
  voice:
    https://desk.example.test: https://desk.example.test:7440
    http://192.0.2.1:7842: http://192.0.2.1:7440
```

- Both sides are written as the browser shows them, with no path and no slash
  at the end. A page opened over HTTPS can only use an HTTPS address. With
  Tailscale Serve: `tailscale serve --bg --https=7440 http://127.0.0.1:7440`.
- Put the same Console addresses in Slop Voice's `allowed_origins`.
- A page may connect to the one address given for it, and to no other.
- Slop Voice has no sign-in of its own. A gateway that asks for one on its
  address must let the browser's cross-origin calls to it through.

**Voice** appears in the navigation, and on the landing page, while Slop Voice
is ready. It opens the conversation you came from, or else the one last used.
The microphone needs HTTPS: at a plain HTTP address the page says so.

- **Hold to talk**, and speak once it says *Listening*. Let go to send. The
  space bar and Enter work too. The first hold may only bring the browser's
  question about the microphone: allow it and hold again.
- **To discard**, slide off the button or press Escape. A phone call, leaving
  the page or losing the connection discards what you are in the middle of
  saying. If you had finished, the page still writes it down, and asks before
  sending it if you have left the conversation.
- **The microphone is on only while you hold,** or while a hands-free
  conversation goes on. Recordings aren't kept.
- **It leaves your input level alone.** If you are hard to hear, turn the
  microphone up in the system's settings. A browser that did so itself would
  turn you down while a reply plays, just when you talk over it.
- **It asks first** when a word or number may have been misheard, and always
  when a command that is hard to undo names a number, such as "merge ticket
  234". It reads the question out with the ticket's title. Answer on screen,
  or hold the button and [say](#answering-the-page) "send", "discard" or the right number. A corrected
  number is read back and needs a "yes" of its own. An answer that isn't clear
  sends nothing. Once you have answered on screen, the reading stops, or doesn't
  begin. After the connection to Slop Voice was lost, an open question
  can only be answered on screen.
- What you say while the agent works waits for its next turn. Hands-free, what
  you add before you hear anything back [is part of the same request](#going-on-after-a-pause).
- **Replies** to what you said here are read aloud, one for each turn.
  History and replies to typed messages aren't, but **Read aloud** says any of
  them. Talking again or **Stop speaking** silences a reply, and never stops
  the agent's work. One that should have been read aloud and couldn't be is
  marked *Not spoken*.
- **The messages follow the newest one** until you scroll up. Then what you are
  reading stays where it is, and **Jump to latest** says when there is
  something new. Tap it, or scroll to the end, to follow again.
- **For more of a reply** that was read aloud, use **More detail aloud** or say
  just "give me more detail". It says more of the same reply and asks the agent
  nothing. "Give me more detail about the migration" goes to the agent.
- **While the agent works** you hear milestones, at most one a minute unless you
  [set it otherwise](#voice-settings), and whatever fails or needs you. Nothing
  is said of single commands and tools.
- **While you wait for an answer** to something you said, a soft double tone says
  that it was sent. If nothing is said for two seconds, a few words say that the
  agent is on it, or that your request is waiting in line. After 15 seconds you
  hear what the agent last said it is doing, if that is due, or that it is still
  working, and after that seldom. A quick answer comes without any of these
  words, and "stop" ends them until you ask for something else. They don't count
  as hearing back: what you add is still part of the same request.
  [One setting](#voice-settings) turns off the tone and the words.
- If an answer to a send is lost, the page says so. **Try again** can't send it
  twice.

Change conversation by tapping its name at the top, which lists them with the
last used first, or by voice:

| Say | What happens |
| --- | --- |
| "Switch to the release planning chat", "Open the conversation about ticket 234" | Goes to it |
| "Switch chats", "Change chat", "Show my chats", "Switch to another chat", "a different chat", "some other chat", "one of my other chats" | Hands-free, opens the list and [asks which](#choosing-from-the-list), or offers the only other one. One that is really called "Another" is still found by its name |
| "Go back to the last chat" | Goes to the one before |
| "New chat", "New chat for ticket 234", "New chat called release planning" | Makes one with this one's harness, model, effort and mode, and goes to it |
| "Switch to the new chat", "Open the new chat" | Goes to the newest one that has [no name yet](#what-a-new-conversation-is-called) |
| "Call this chat Mars", "Rename this chat to Mars" | Renames it, and says the new name |
| "Change the name back" | Gives it its old name again |
| "Which chat is this?" | Says its name |

- Each has to be all that you say, and to say "chat" or "conversation", except
  for going to one by its name, below. The page acts on these itself, and on
  silencing and cancelling below. Everything else goes to the agent.
- "Switch to", "go to" or "take me to" a name without "chat" goes to the
  conversation of that name. If none has it but one comes close, misheard
  perhaps, the page asks "Did you mean …?". If none comes close, the words go to
  the agent, so "switch to the new API" is still work. "Open" without "chat"
  needs the exact name, as "open a pull request" is work too.
- A name that only sounds the same is asked about too: "the T chat" for one called
  Tea, "the two chat" for one called To. If Tea and Tee both exist, it asks which.
  A single letter is always taken for a conversation, never sent to the agent.
  Hands-free, a name said by itself, too short to be sure of, is asked about if a
  conversation is called that, and otherwise held back.
- Hands-free, a switch that may not be finished ("Switch to the", "Switch to the
  release planning") waits a second for the rest, so that a pause doesn't cut it
  in two. "Switch to the" with nothing after it does nothing.
- The page says which conversation it is in after every change.
- One such command right after another takes its place. The page does the new one,
  and then says of the other: "“Open the chat for ticket 47” wasn't done."
  What the page shows about words that went nowhere stays, beside whatever else it
  has to say, until the user talks, types or goes elsewhere.
- If you go to another conversation while the page still waits for the rest of a new
  name, or for what you said after a switch, it does nothing with those words, and
  says so there.
- "The 27 December chat" finds one by when it was made, if none has that name.
- To rename by touch, use the pencil beside the name, at the top or in the list.
  **Undo** beside "This chat is now called Mars" takes a new name back. "Change
  the name back" does too, until you ask the agent something else: after that say
  "Change this chat's name back". Two conversations can have the same name, and
  the page says so. Hands-free, a new name waits a second for the rest of it.
- If several go by a name it asks which. If none does it never guesses: it
  shows the closest, and **Send as a message** gives your words to the agent
  instead. It looks at the 200 last used that aren't archived.
- To choose, say its place once it has asked: "second", "two", "number two", "the
  second one", "switch to the second one" or "the second voice chat". "Last" works
  too. A chat called "Two" or "Second" comes before a place, and a place that isn't
  on offer is asked about again. It says so each time it can't read an answer, and
  goes on asking until you choose, say "cancel" or tap. Said when nothing is being
  chosen, "second" is a word like any other. "Switch to the voice chat,
  the second one" said in one go still asks, as you haven't heard their order yet.
- **The one you leave keeps working.** Its reply isn't read out elsewhere. The
  list shows which are working, have something new or wait for your answer.
- What you say goes to the conversation that was open when you began to say it.
  If you had left by the time it was written down, the page asks first.

#### Choosing from the list

Hands-free, "Switch chats" and the like open the list, and the page asks "Which
chat?" and names the last used, three at most. It leaves out names that are hard to
say, such as a path or a time, and those with a word like "stop" in them. The
question is shown above the list, and the microphone below it.

- Answer with the name of any chat in the list, "second", "two", "the last one" or a
  tap. The name is enough by itself. The places are those of the chats in the
  question.
- If several go by that name, it asks which of them. If one comes close, it asks
  whether you meant that. Anything else it asks about again, saying what it heard,
  [for a while](#answering-the-page). None of it goes to the agent.
- "Cancel" closes the list and stays in this chat, also while the page still talks.
- By touch, opening the list says and asks nothing, and the microphone is off. With
  the button to hold, "Switch chats" only opens the list, and "Switch to another
  chat" asks which without it.

#### What a new conversation is called

One that you give no name is called "New chat", until you ask something in it.
Then the page names it after that, so that you can ask for it aloud: "Tell me
about Mars" makes it Mars.

- A name is one to three plain words, and not one that could be mistaken for
  another conversation's, by ear either. A second one about Mars gets a word more,
  such as Mars moons. If every name would be too close, it stays "New chat" until
  the next thing you ask.
- "Hello" or "Testing, testing" is nothing to name it by, so it waits.
- It is named once, and never if you have named it yourself.
- Slop Voice's summariser thinks of the name, so your words go where replies go to
  be summed up, under the same agreement. It gives way to an answer that is to be
  read aloud. Without a summariser, or if it fails or is too slow, the name is the
  first telling words of what you asked.
- Conversations from before that are called "Voice chat" and a time are named the
  same way, one after another, when you next open the page. Those with nothing to go
  by keep that name.
- One for a ticket or a repository has its name from that.

**Start hands-free** keeps the microphone on, so that you can just talk. It is
there once Slop Voice has speech and turn detection.

- What you say is sent when you have finished, not when you pause to think. The
  same rules apply: doubts are asked about, and what you say while the agent
  works waits, unless it goes on from [what you just said](#going-on-after-a-pause).
- **One line holds all of it:** the microphone, which swells as it hears you, how
  loud you are, what the page is doing if there is anything to say, and an X to
  end.
- **What may not have been you isn't sent.** The newest is shown with a bin to
  dismiss it and an arrow to send it, and the microphone stays on. **2 more not
  sent** opens the others, with **Dismiss all**. The buttons do nothing for the
  first half second, in case the words changed under your finger. Held back is a word or scrap too short
  to be sure of, "Start talking", or "Start" with nothing after it for a second (it may
  have been "Stop", so it silences the reply too), a phrase that speech recognition
  makes up from faint noise ("Thank you"), and talk that is much quieter than
  yours, such as a video's. "Yes", "no" and "stop" still work on their own.
  The first voice it hears is taken for yours, so start talking before the
  video does. If you have moved away and are held back, sending it teaches the page.
- **A scrap that is most likely nobody's isn't shown at all.** It goes straight to
  **Not sent** in the voice settings, and nothing is said of it. It has at most a
  quarter of a second of speech and is clearly quieter than you, so it can be
  neither before the page has heard you. "Stop", "start", "yes" and "no" are
  always shown.
- **Clear or send it by voice**, hands-free:

  | Say | What happens |
  | --- | --- |
  | "Dismiss that", "Dismiss", "Dismiss it", "Discard that", "Discard", "Discard it", "Clear that", "Delete that" | Clears the newest |
  | "Cancel", "Cancel that", "Never mind", "Forget it" | Clears the newest, if there is [nothing else to end](#what-cancel-ends) |
  | "Dismiss all", "Dismiss everything", "Discard all", "Discard everything", "Clear all", "Clear them", "Delete all of them", "Get rid of them all" | Clears all of them |
  | "Send that", "Send", "Send it", "Yes, send that", "Send the message" | Reads the newest back, and sends it once you say "yes" |

  It has to be all that you say, and the page waits a second for more, so "Dismiss
  that idea and try again" goes to the agent. So do these words when nothing is
  held. If the agent has just asked you something, only "dismiss", "send that" and
  "send the message" are about what is held: "Delete that", "Clear all" or "Send it"
  answers the agent, and so does "Discard that". Each is about what was held as you
  began to speak, not what came since. While the page asks you something else,
  "dismiss" and "discard" answer that, and only "dismiss the held message" or
  "dismiss all held messages" clears any. What was cleared is in **Not sent**.
  "Dismiss all" is sometimes heard as "dismissal", or as something close to it such as
  "dismissable", so those clear all of them too. "Dismissed" is heard for "dismiss" as
  well as for "dismiss all", so if more than one is held, the page asks which you meant.
  Slop Voice isn't told to expect these words: that made it no better at them
  ([measured](../../slop-voice/accuracy/README.md#dismiss-all)).
- **Left alone, it goes after two minutes.** The time stops while you have the list
  open, are asked about one, or can't see the page, and then starts again.
- **Not sent**, at the top of the [voice settings](#voice-settings), has the last 20
  that were dismissed, left or never shown, each with an arrow to send it to the conversation it
  was said in. They are only in the page's memory: loading it again forgets them.
- **"One message wasn't sent"** is said once, after three seconds of quiet, and not
  again until you have done something about it, or have sent something else with
  nothing held. It isn't said in quiet hours, nor of what was most likely noise or
  "Stop".
- **"Yes" or "no" said again** just after you answered the page aloud is held back
  in the same way, for 15 seconds, as you may not have noticed that it was taken.
  It goes to the agent if the agent's last message, not replied to yet, has a
  question in it.
- **"The second one" said too soon** after you asked for another conversation, or
  when there was nothing to choose from, is held back in the same way. It goes to
  the agent if you have said something else since, or 30 seconds after the page
  stopped asking, or if the agent's last message has a question in it and the page
  isn't asking you one.
- **Talk over a reply** to silence it. The rest of it isn't read, and the agent
  works on. **Interrupting a reply by talking** sets how readily that happens:
  *Low* if noise, or the reply itself, sets it off; *High* if you have to raise
  your voice; *Off* to use **Stop speaking** alone. *Low* also holds back more of
  what is quieter than you. "Stop" is enough, unless the reply has that word in it
  itself, or one like it such as "start": then say "stop talking". The setting is
  in the [voice settings](#voice-settings).
- **Tap the microphone** to mute it, and again to be heard. Muted, it is off, has a
  line through it and says so. That drops an unfinished sentence. Replies are
  still read aloud.
- **It ends** with the X, when you leave the page or switch to
  another app, and [when the connection is lost](#when-voice-is-lost), with a
  falling tone. It never starts again by itself.
  The screen stays on meanwhile, if the browser lets it.
- **[Answer the page](#answering-the-page) aloud** once it has finished asking. While the
  question is read, only "stop" or "cancel" (or "be quiet" and the like) counts,
  and drops it, as over a reply. A reply that waits behind the question is dropped
  with it. Anything else said then stops the
  reading, which begins again with nothing heard, so that the question's own
  words can't answer it. A reply that waited is read first. If you answer on screen or go to another chat before that
  is written down, the page says that it wasn't sent. Going to another chat ends the
  reading: a question that goes along is read there once, after the chat's name.
  Nothing at all is heard while it is read if
  **Interrupting a reply by talking** is *Off*, or if the question has such a word
  in it itself, such as "start"; the page says so. The
  browser still shows the microphone as on: turning it off may cut off the start
  of the question on a phone. What may not have been you doesn't answer.
  A question about sending reads out the whole message, as a yes sends it.
  Questions with no voice hint on the card are answered
  on screen.
  The microphone is also off while the list of conversations is open.

#### Answering the page

Say what is on one of the buttons. The card has the words, as in "Say “send” or
“discard”", and "please", "it" or "that" may go with them. "Yes" and "no" always work
where there are two sides to it.

| It asks | Say | Or |
| --- | --- | --- |
| Is this right? (a message) | "send", "discard" | the right number |
| Send this to the other conversation? | "send", "discard" | |
| Is this right? (a command) | "go ahead", "cancel" | "send as a message", another ticket's number |
| Which conversation? | its name, "the first one", "cancel" | "send as a message", if it isn't over the list |
| Start a new conversation? | "start", "cancel" | "send as a message" |
| Send this? (held back) | "send", "don't send" | |
| Clear this? | "clear", "keep" | "the last one", if there are several |
| Cancel the agent's turn? | "yes, cancel it", "keep it going" | |

- **"Discard" and "dismiss" are the same**, and mean no, except to "Clear this?", where
  they clear.
- **"Cancel" is a no**, except to "Cancel the turn?", where it could mean either. The
  page asks again. "Send" agrees to nothing there.
- **Ask for help** if you lost track or can't see the screen: "help", "what are we stuck
  on?", "what was that?", "say that again", "what can I say?", "where are we?" and the
  like. The page says what it waits for, the words it is about, why it asks and what you
  can say. The question stays open, nothing is sent, and you can ask as often as you
  like, in quiet hours too. With no question open these words go to the agent.
- **You hear it each time you aren't understood**, with what you can say. Hands-free, the
  page can't tell you from a television, so words that are no answer get three such
  replies in a row. After that they are only shown, until it was quiet for half a minute.
  Something close to an answer, such as a "yes" that was too short, always gets one, and
  so does "help". A cough, or somebody talking further away, gets none.
- **"Send" or "yes" alone counts sooner with Parakeet.** That model is never as sure of a
  short word as it should be, so Slop Voice asks less of it for "yes" and for the very word
  that the page waits for. "Yes" then nearly always counts
  ([measured](../../slop-voice/accuracy/README.md#an-unsure-yes)). For "send" it often writes
  down something else. If it does, say "send the message"
  ([measured](../../slop-voice/accuracy/README.md#an-unsure-send)).
  Said much more quietly than you usually talk, or begun while the question is read, it
  doesn't count. If it wasn't clear enough, the page says so and asks again.
- A conversation that is called "Help" or "Discard" is chosen by its place, such as "the
  first one", or with "Switch to the help chat". The page gives no chat such a name itself.

#### What "cancel" ends

Hands-free, "cancel" and "cancel that" are for the first of these that there is as
you begin to speak:

1. **A question of the page's.** They mean no. While it is still read out, only
   "cancel" does.
2. **The agent's turn.** They silence the page and cancel the turn, as "cancel the
   turn" does, whether or not anything is being read. The page says that it did, or
   [asks first](#cancelling-the-agents-work) if you may have meant something else.
3. **Something read aloud or a question of the agent's**, with no turn running. "Cancel"
   only silences the page, and "cancel that" goes to the agent. The same goes for what
   you have just said and the agent doesn't have yet, and for a chat that the page is
   looking for.
4. **What is held.** They clear the newest. If the agent's turn ended in the two
   seconds before, you may have meant that, so the page asks "Clear it?" first.
   "One message wasn't sent" is about what is held, so "cancel" said to that clears it
   if no turn is running.
5. **Nothing.** "Cancel" does nothing, and "cancel that" goes to the agent.

"Never mind" and "forget it" never cancel the agent's work: they mean no to a question
of the page's, clear what is held if there is nothing else to end, and otherwise go to
the agent. "Stop" and "quiet" only mean no or silence the page, and clear nothing.

#### Going on after a pause

A pause can look like the end of what you say, so "Fix the bug", a pause, and
"but change nothing yet" may arrive as two. Hands-free, everything you say
until you hear something back is one request:

- What wasn't sent yet is sent as one prompt. If the page was about to ask you
  about the first part, it asks about the whole.
- What was already sent is added to. Codex and Claude Code take the rest into
  the turn they are working on. Other harnesses, and a Claude Code too old to
  tell what it has read, take it as their next turn. Nothing is dropped. What
  the agent did in between stays done.
- A reply to only a part isn't read aloud, and is marked *Not spoken*. If you
  only coughed, or discard what you added, it is read after all.

Once you hear a reply, or how the work is going, what you say next is a new
request.

#### Cancelling the agent's work

Use **Cancel turn**, or say just "cancel", "cancel that", "cancel the turn" or "stop
the turn". It cancels the turn that was running as you tapped or began to speak: if
that has ended, the page says so and leaves the next one alone. Prompts waiting
behind it are dropped too, and the page says how many. Hands-free, what came of it is
also read out.

It asks "Cancel the turn?" first, aloud if hands-free, if

- the words may have been misheard
- the turn had only just begun, so that you may have meant the one before
- the page was itself saying the word just then
- you said only "cancel" or "cancel that" while the page had something else of its own
  going on, such as a question you hadn't heard yet or a chat it was looking for, or
  was telling you of what is held.

Say "yes, cancel it" or "keep it going", or tap. Any other question waits, and is asked after that. A clear
"cancel" is rarely in doubt ([measured](../../slop-voice/accuracy/README.md#cancel-and-second)),
so mostly it is done at once. What was said too far away, or by the page, never
cancels anything.

"Stop" or "quiet" alone only silences the reply, and isn't sent to the agent. In
answer to a question, "stop" and "cancel" mean no, except that "cancel" is asked about
again if the question is whether to cancel.

### Check my setup

**Check my setup**, in the voice settings and on the page before the first
conversation, takes about two minutes on the phone or computer you are going to use.
It has eight steps, at your own pace, and any of them can be skipped:

- **Listen** to a reply, and say whether it was smooth
- **Talk** as usual, softly and from further away. It shows what was heard, and how
  long the answer took
- **Say nothing**, then let a video or somebody else talk. It shows what was taken for you
- **Say "Stop"** over a reply, and switch chats by voice

You talk to a pretend chat, so nothing reaches an agent or a ticket. What you say still
goes to the services that the conversation uses. The result says in plain words what
works and what to do about the rest. It offers a change of
[sensitivity](#voice-settings) only where that would help. The page keeps counts, times
and loudness while the check is open, and drops the words it shows you when you go on.

### When voice is lost

Losing the connection turns the microphone off and silences playback at once.
The agent goes on with its work.

- **Type instead** in the box that appears. The same rules apply as to speech,
  and the reply is read aloud if voice is back by then. The page never clears or
  sends what you typed. The box goes once you talk again, unless there is text
  in it.
- **It connects again by itself,** at first after half a second and then less and
  less often, up to every half a minute. Coming back to the page or to the
  network has it try at once. A page out of sight waits until you look.
- **The microphone stays off** until you hold the button or start hands-free. What
  was cut off isn't played again.
- **If only Console is out of reach** for more than ten seconds, the microphone
  goes off as well, as nobody would get what you say.
- **If the page is reloaded** while something is being sent, it looks whether
  that arrived and says so if it didn't. It sends nothing again by itself.
  Until then the browser's tab keeps which message it was, and never its words.
- *Can't reach Slop Voice* can mean that it is down, that a gateway wants you to
  sign in again, or that this address isn't in its `allowed_origins`: a browser
  can't tell them apart.

### Voice settings

The button at the top right sets how the open conversation is heard and spoken.
Each conversation has its own settings, kept in this browser and nowhere else.
Those you haven't changed follow the
[defaults in Slop Voice](../../slop-voice/README.md#how-a-new-conversation-starts).
They change only what is spoken: the replies on screen, and what the agent is
asked, stay the same.

- **Style, length, tone and code** shape what is said of a reply. Failures,
  warnings and questions for you are spoken in every style.
- **Voice and speed**, with **Hear a sample**.
- **Progress** is every milestone, one a minute at most, or only what needs you.
- **Say that it heard you and is working** is on until you turn it off. In quiet
  hours, and where nothing can be spoken, there is neither tone nor words.
- **Quiet hours** go by the device's clock. Nothing is spoken by itself then,
  warnings and questions included: they are only on screen. What is being said
  as they begin stops. The page says so,
  and **Speak anyway** lifts it until they end. What you ask to hear is still
  read out.
- **Names to listen for** help with names that are often misheard. Keep them few.
  **How to say a word** is for voices that can take it. The page says which of
  them Slop Voice can't use, and leaves those out.
- **Services**: which one writes down what you say and which one speaks, of those
  [Slop Voice offers](../../slop-voice/README.md#what-a-conversation-can-choose).
  Two that Slop Voice runs itself also say how they differ, such as "fast" and
  "more accurate, slower".
  A change holds from the next words on, in the same conversation. If the one
  you chose stops working, the page says so and uses no other in its place.

**Before your words go to another machine** the page names the service, its host
and what it would be sent, and asks. Until you allow it, nothing goes there:
if it writes down what you say, you can't talk; if it speaks or shortens
replies, they stay on screen. Your answer holds for all conversations in this
browser, and it asks again if the host changes. While a conversation uses such a
service, *Uses …* below the button to talk names it. **Stop allowing** is in the
settings. The keys to these services stay with Slop Voice.

It is made for Chrome on Android. Safari on an iPhone is untested.

### Look after Slop Voice

**Settings → Look after Slop Voice** does over the network what the
`slop-voice` command does on its machine:

| On the page | The command |
| --- | --- |
| Health | `slop-voice health` |
| Configuration: check the file, then reload | `config check`, `config reload` |
| Models: install, verify, update, remove | `model list`, `install`, `verify`, `update`, `remove` |
| Graphics cards | `model devices` |

It also shows each provider's settings and the voice defaults. It doesn't edit
the configuration file: do that on the machine.

- **It is off until you make an admin key** on Slop Voice's machine. The page
  says how, and so does
  [Slop Voice's guide](../../slop-voice/docs/administration.md#who-may-call-it).
- **It asks for that key only over HTTPS**, or in a browser on Slop Voice's own
  machine. It keeps the key in memory, never in the browser's storage. A
  reload or **Forget the key** forgets it.
- **Check the file** says what a reload would change, and which data would leave
  Slop Voice's machine. For an invalid file it names the setting and the line.
  `config check` has the rest, which can quote a key.
- **A reload is safe while someone talks.** What is being said finishes as it
  began. If anything can't be loaded, Slop Voice goes on as it was.
- **Installing a model doesn't use it.** The page shows what to put in the
  configuration.
- Installs and reloads go on if you leave the page, and it finds them again.
- Keys, file paths and download addresses are never sent to the browser.

## Ticket management

Use **New ticket** in Dashboard or Work. Preparing requests refinement.
Open skips refinement and waits for unresolved dependencies before work
starts. Assignment to `me` schedules the ticket. Leave the assignee empty
to keep it off the scheduler. Repository order matters on GitHub, where
the first repository owns the issue. **Team workflow** chooses whether this
ticket is in or out of the chart, overriding the default for new tickets the
user files; a ticket keeps that choice. A cancelled blocker still blocks, so
changing a ticket's status to cancelled asks [what the tickets that wait on
it do](concepts.md#cancelling-a-ticket-others-wait-on), as the Kanban does.
**Needs** says [what a host must provide](concepts.md#where-a-ticket-runs).
Use **Hand over agent** to change a live run. The daemon checks plan
limits, stops the outgoing worker and keeps its worktrees for the successor.
**Settings** shows effective concurrency limits and their sources. A reset
removes a runtime override. Raising a limit can start work immediately.
It also has a switch for each [safe deletion setting](configuration.md#keys),
and for the team workflow default for new tickets the user files, saying what
each does. A switch overrides the config file, says so, and can be put back to
the file's value; the workflow default changes only new tickets the user files
(an agent's ticket follows the ticket it was filed from), never an existing
ticket's row, kind or stage. The kanban's refusal of a delete one of them
guards (codes `ticket_waited_on`, `ticket_github_backed`) links here.

The generated management clients use the same protected Connect transport
as reads. `ManagementService` creates and edits tickets. `TicketContextService`
handles comments and blockers. `SchedulingService` handles assignment and
handovers. `CapacityService` changes concurrency. `SettingsService` changes
the safe deletion settings and the team workflow default for new tickets the user files. `SharingService` [publishes a ticket as a GitHub
issue](sharing.md): ShareTicket takes the approval that PreviewShare returned
for the same request. Commands run as the user.
These services omit agent credentials, raw settings, config reload,
permission replies and discussion resolutions. The CLI continues to use the private control socket.

- Use a fresh request ID per create or comment. Retry an interrupted
  submission with the same ID and identical fields. The daemon saves a
  fingerprint and the resulting ID in state.db across restarts. Reusing
  a key with different fields or across ticket and inbox commands conflicts.
  If the daemon stopped between reserving the key and saving the result,
  it refuses to repeat the write.
  Check the queue and any external issue before starting a new submission.
- Start edits from GetTicket and send only changed fields. Omitted fields
  stay unchanged, including masked text. A supplied spec or repository
  list replaces the whole group. Use the returned status transitions.
  EditTicket, AssignTicket and MoveTicket require the original ticket
  version. MoveTicket also requires the live agent ID. An aborted command
  requires a fresh read and review of the draft. ChangeBlocker acts on
  one edge, leaving other edges alone.
- ChangeConcurrency takes one of the dashboard's concurrency entries as
  the expected value and source. Omit the new value to reset it. The
  daemon validates the resulting limits together and wakes the scheduler.
- Refresh work views after a command. A successful response confirms the
  write, while the scheduler determines when work starts. Drafts and retry
  IDs stay in memory in the current tab and are lost on reload.

## Local data retention

The generated `RetentionService` uses the same developer-only Connect
transport and browser protections as other commands. See the
[retention rules](concepts.md#transcripts-and-retention) for the effects
of each selection. These operations never contact a forge or a provider.

- `PreviewRetention` takes a kind of `expired`, `ticket`, `conversation` or
  `age`. Send a positive decimal `id` for either single selection, or a
  positive `days` for age. The response includes the effective windows,
  automatic cleanup status, group metadata and a single-use token. A
  nonempty hold excludes that group. The daemon keeps up to 32 previews
  for ten minutes. Restart invalidates all tokens.
- `ConfirmRetention` takes the token and an action of `purge`, `enable`
  or `disable`. Only an expired preview can change automatic cleanup.
  Enabling schedules future sweeps. A one-off purge leaves that setting
  unchanged. If any selected group is early, obtain explicit acknowledgement
  of irreversible early deletion before setting `confirmEarly`. Refresh
  the preview after a stale or ambiguous response.
- The dashboard's `retentionGeneration` changes after deletion or daemon
  restart. Invalidate stale ticket, chat, transcript and media views when
  it changes. Preserve unsent drafts and terminal controls.
