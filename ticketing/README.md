# ticketing

The contract between slop-bot and a ticketing system, shared by every
system that implements it: slop-bot's local mode, and slop-tickets.

- `tickets`: the `TicketingSystem` interface and its types, the rules every
  system enforces (`rules.go`), and the event policy that says what each
  write puts on the feed (`policy.go`). Its package doc says who is acting:
  how a remote system learns which user, machine and agent a call is for.
- `ident`: ticket, agent and machine ids, principals, and ticket-id
  namespaces with their path-safe spelling.
- `conformance`: the suite every system runs. `Run` is the contract;
  `RunTotalOrder` adds what only a one-writer system keeps.
- `local`: the SQLite system: slop-bot's local mode, its projection of a
  remote system (GitHub Issues), and slop-tickets' store.
- `api`: slop-tickets' network API: the schema (`proto`), the Go generated
  from it (`gen`, by `generate.sh`), and how the contract's types and errors
  cross it. `check.sh` holds the schema to staying compatible.
- `client`: a `TicketingSystem` that is a slop-tickets server elsewhere.
- `sqlitex`: the SQLite helper under it and slop-bot's `state.db` (WAL, one
  writer, migrations, snapshots), with `sqlitextest` for tests.
- `memory`: an in-memory system that passes the whole suite, for this
  module's own tests and as a fast fake.

A system calls the rules and the policy inside the write they judge; they
run in the system (the server, for a remote one), never in its clients.

Consumed through `go.work`, like the `go-*` modules. slop-bot's `go.mod`
also pins it for `GOWORK=off` builds: after a change here, bump that pin
(`dev-tools/lint/README.md`, gopins).

## Tests

`./test.sh` runs them; plain Go, no Docker.
