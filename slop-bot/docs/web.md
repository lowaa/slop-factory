# Browser interface

The daemon serves the app and its API only when enabled in `slop-bot-config.yaml`.
Both settings take effect on restart. The CLI continues to use its private
Unix socket.

```yaml
web:
  enabled: true
  listen: 127.0.0.1:7842
```

**There is no login. Anyone who can reach this port has developer access.**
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

## Distribution

From the repository root, `go build -trimpath -o /path/to/slop-bot
./slop-bot/cmd/slop-bot` includes the checked-in Vite output in
`slop-bot/internal/webapi/dist`. Use `-tags cli_only` to omit the shell
for API-only development. Both builds work without Node. After changing
the UI, run `npm ci` and `npm run package -w slop-bot/frontend`, then commit
the generated directory with the source. The frontend suite compares
a fresh build to this directory. See the [frontend guide](../frontend/README.md)
for hot reload and the isolated browser and upgrade tests.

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
  warning). Protobuf JSON omits false values. Feed errors, process details,
  paths and credentials stay private. No CLI routes are mounted here.
- `/media/` serves binary HTTP. `/terminal/` is reserved for terminal
  WebSocket traffic.
- Use same-origin POST with `Connect-Protocol-Version: 1`. Host must be the
  destination IP and port, or `localhost` with the same port on loopback.
  Omit the default HTTP port. Origin must exactly match that HTTP origin.
  If sent, `Sec-Fetch-Site` must be `same-origin`. There is no CORS or
  forwarded-header trust. A development proxy must validate its own Host
  and Origin before translating both to the backend origin.
- RPCs have a 64 KiB request limit on the wire and after decompression.
  The server allows 5 seconds for headers, 10 for the request, 15 for the
  response and 60 between requests. Streams renew the 15 second write
  deadline and send at most 32 items per batch. Each follower waits for
  the write before reading more events. Disconnects cancel only that read.
  All RPC responses use `Cache-Control: no-store`.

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
arguments, permission inputs, process environments, local worktree paths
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

## Inbox commands

The browser adapter should call the following Go methods with a valid user
principal and a `state.UserMessage` containing the exact agent ID, nonblank
body and a fresh request ID for each user action. These methods add no routes.

- `Manager.SendMessage(ctx, user, message)` sends text. Even "merge" or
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
byte ranges support seeking. The local store streams sequentially, so a
late range reads and discards the prefix on the server. Replace `content`
with `download` to force a binary attachment. Only recognized raster image,
audio and video signatures are eligible for inline playback. Other bytes,
including HTML, SVG and Markdown, always use a binary attachment. Fetch
text as data for a safe renderer. Never insert raw markup or navigate to an
active blob URL on this origin. No preview files are required.

Use the exact browser Origin for all transfers. A GET or HEAD without
Origin needs `Sec-Fetch-Site: same-origin`. Keep URLs free of query
parameters, names and credentials. Responses are private and must stay
out of service worker caches.
