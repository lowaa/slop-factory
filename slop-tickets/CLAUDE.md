# slop-tickets

The repo's [CLAUDE.md](../CLAUDE.md) applies. This adds what is particular to
the server.

It implements `tickets.TicketingSystem` for several machines, and nothing
more. It never:

- Runs or knows about agents or harnesses.
- Touches git, forges, pull requests or CI.
- Stores secrets other than token hashes.
- Has a web UI, sign-up or several tenants.
- Reports or tracks usage.

- `cmd/slop-tickets/scope_test.go` holds it to a line budget, a list of its
  packages and no import of slop-bot. Don't raise the budget or add a package
  to get past it: ask on the ticket.
- Rules about tickets belong in `ticketing/tickets`, and are judged in the
  store's transaction. A handler here translates, and decides nothing.
- A new method needs its `access` option in `ticketing/api/proto`, and a line
  in `calls` (`internal/server/access_test.go`), which tests each method
  without a token, with a revoked one, and from another machine.
- Break the code and watch the test fail for anything about tokens, claims or
  request ids.
- The schema only grows: machines are upgraded after the server.
