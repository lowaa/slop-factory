# Browser API

The daemon serves an API only when enabled in `slop-bot-config.yaml`.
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

## API-only development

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
- `/media/` and `/terminal/` are reserved for binary HTTP and terminal
  WebSocket traffic. Neither is served yet.
- Use same-origin POST with `Connect-Protocol-Version: 1`. Host must be the
  destination IP and port, or `localhost` with the same port on loopback.
  Omit the default HTTP port. Origin must exactly match that HTTP origin.
  If sent, `Sec-Fetch-Site` must be `same-origin`. There is no CORS or
  forwarded-header trust. A development proxy must validate its own Host
  and Origin before translating both to the backend origin.
- RPCs have a 64 KiB request limit on the wire and after decompression.
  The server allows 5 seconds for headers, 10 for the request, 15 for the
  response and 60 between requests. Future streams should renew the write
  deadline per flush via `http.ResponseController`, stop on request or
  daemon cancellation and resume from a cursor. Keep agent lifetimes
  independent of a browser disconnect.

## Regenerate bindings

From `slop-bot/`, edit `webapi/proto/slopbot/web/v1/web.proto`, then run

```sh
npm --prefix webapi ci --ignore-scripts
npm --prefix webapi run generate
git diff -- internal/webapi/gen webapi/gen
```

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
