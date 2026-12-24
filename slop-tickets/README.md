# slop-tickets

One ticket list for several slop-bots. It is a single binary with a SQLite
file: slop-bot's own ticket store (`ticketing/local`) behind a network API,
so the rules are the same ones, and a slop-bot's `tickets.db` opens in it
unchanged. It implements `tickets.TicketingSystem` and nothing more.

## It never

- Runs or knows about agents or harnesses.
- Touches git, forges, pull requests or CI.
- Stores secrets other than token hashes.
- Has a web UI, sign-up or several tenants.
- Reports or tracks usage.

Those are slop-bot's, or nobody's. A test holds the server to 2,600 lines of
Go (this module, `ticketing/api` and `ticketing/client`; the store, tests and
generated code apart), to a list of packages, and to importing nothing of
slop-bot (`cmd/slop-tickets/scope_test.go`). Going over is asked for on a
ticket first.

## Install

On the host that will serve, from the repo root:

```sh
go build -o ~/.local/bin/slop-tickets ./slop-tickets/cmd/slop-tickets
mkdir -p ~/.config/slop-tickets
echo "SLOP_TICKETS_LISTEN=$(tailscale ip -4):7420" > ~/.config/slop-tickets/env
slop-tickets service install
loginctl enable-linger   # so it runs while you are logged out
slop-tickets health --listen "$(tailscale ip -4):7420"
```

`service install` writes a systemd user unit that runs the binary you call it
with, enables it and starts it. `slop-tickets service` also has `status`,
`stop`, `start`, `restart` and `uninstall`, which leaves the database and
settings. It needs systemd: on macOS, keep `slop-tickets serve` running
yourself.

The service's settings are `SLOP_TICKETS_LISTEN` and `SLOP_TICKETS_DB` in
`~/.config/slop-tickets/env`, not those of your shell. After a change,
`slop-tickets service restart`. For anything else, such as another flag for
`serve`, use a drop-in (`systemctl --user edit slop-tickets`): an install
replaces the unit, and leaves drop-ins alone.

### If you copied the unit by hand

Before `service install` there was a unit file to copy. To take it over, build
the new binary and run `slop-tickets service install`. It writes the same path,
`~/.config/systemd/user/slop-tickets.service`, and restarts the server on it.
The settings and the database stay as they are. If you had edited the unit,
move your changes to a drop-in first, as they are overwritten. A build from
before this has no `service` commands: if you go back to one, use
`systemctl --user start slop-tickets`, which works on either unit.

The database is `~/.local/share/slop-tickets/tickets.db`, unless `--db` or
`SLOP_TICKETS_DB` says otherwise. The commands below work on that file
directly, beside the running server: run them on its host, as its user.

To start from a slop-bot's tickets, stop that slop-bot and
`slop-tickets restore <its tickets.db>` before the server first starts. The
whole of it, with a dry run and the way back, is in [slop-bot's
guide](../slop-bot/docs/slop_tickets.md#move-a-hosts-tickets-to-a-server).

## The network

It listens on one address, `127.0.0.1:7420` until told otherwise, and that
must be loopback or a Tailscale address. It refuses any other, all
interfaces (`0.0.0.0`) included, and so does the client for a plain
`http://` server.

There is no TLS of its own. Tailscale already encrypts between the machines
and proves which is which; a certificate here would be one more thing to
renew, for nothing gained. A client does take an `https://` address, for a
server behind a proxy of yours that terminates TLS. The server then still
listens on loopback.

Every call needs a token. The one exception is `GET /healthz`, which answers
its own host alone.

## Machines and their tokens

Each user has a token for each machine:

```sh
slop-tickets token create --user aaron --machine <id> --name den
slop-tickets token list          # with how far behind the feed each is
slop-tickets token revoke 3
```

`create` prints the token once; only its hash is kept. Revoking takes effect
at the next call, and an open feed ends within 15 seconds. To replace a
token, create the new one, give it to the machine, then revoke the old one.

A machine is trusted to say which of its agents a call is for, but an agent
acts only while its machine holds the claim of the agent's ticket, and a
machine claims and releases only for itself.

## When a machine dies

Claims don't expire: a machine that is asleep or cut off still has its work,
and handing that to another would put two agents on one ticket. So a person
says when one is gone:

```sh
slop-tickets claim list
slop-tickets claim release --machine <id> 12 15
slop-tickets token revoke 3
```

Be sure that it is gone. What it hadn't pushed is on its disk and nowhere
else.

Revoke its token too: events are kept until every machine with a live token
has handled them, so one that never comes back would keep them for good.
Otherwise events and request ids go 30 days after they are handled.

## Back up and restore

```sh
slop-tickets backup ~/backups/tickets-$(date +%F).db    # while it runs
```

Don't copy the file yourself while the server runs: its last writes may be
in the `-wal` file beside it.

To restore:

```sh
slop-tickets service stop
slop-tickets restore ~/backups/tickets-2026-01-31.db
slop-tickets service start
```

- It checks the backup first, and refuses while a server uses the database.
- What was there is set aside as `tickets.db.before-restore-<time>`, not
  deleted. To undo, restore that.
- The tokens stay as they were before the restore, so one revoked since the
  backup stays revoked. Restored where there was no database, as on a new
  host, it keeps the backup's tokens: revoke again any you had revoked since.
- Every machine starts the feed again from the beginning, as its place in it
  may no longer exist.
- Claims are the backup's. Look over `slop-tickets claim list` before you
  start the server: a ticket claimed since the backup is free again, though
  its machine may still be at work on it.

To move to another host: stop the server, `backup`, `restore` on the new
host, start it there, and give each machine the new address.

## Upgrade

The server first, then the machines. A server answers clients older than
itself (`ticketing/api/check.sh` holds the schema to that); a newer client
may ask for what an older server doesn't have, and is told so rather than
half obeyed. Take a backup first: a newer version may migrate the database,
and an older one refuses it after that. In a checkout of the new version:

```sh
slop-tickets backup ~/backups/tickets-$(date +%F).db
cp ~/.local/bin/slop-tickets ~/.local/bin/slop-tickets.prev
go build -o ~/.local/bin/slop-tickets ./slop-tickets/cmd/slop-tickets
slop-tickets service restart
```

Agents carry on while it restarts. To go back, stop it, put
`slop-tickets.prev` in place, `restore` the backup and start it. What was
written since is only in the file that `restore` sets aside.

## The API

The schema is `ticketing/api/proto`, spoken as Connect with binary Protobuf.
`ticketing/client` is the Go client, itself a `tickets.TicketingSystem`.
Each method declares its access in the schema: a method without one stops
the server from starting, so none can be open by omission.

- A write carries a request id, and one sent again under the same id is done
  once. Claiming and releasing need none: made again, they change nothing.
- A refused call keeps its identity: `errors.Is` holds on the client as it
  does beside the store.
- Admission, limits and errors are go-server-kit's `web/rpc`. A refusal,
  or a failure of the server's own, also carries this schema's `ErrorDetail`,
  for builds from before that. A call that was cut off, unreadable or too
  large doesn't: those builds take it for one that had no answer.
- The feed is a stream from a cursor, and each machine has its own.

## Tests

`./test.sh` lints and tests, `./quality.sh` and `./scan.sh` are the other
gates. The suite is `ticketing/conformance` over real connections, then what
only a server has: tokens, claims between machines, restarts and restores.
`cmd/slop-tickets/v1_test.go` runs it once more between this build and the
last one on Connect v1, each as the server and as the client.
