# slop-factory

[slop-bot](slop-bot/README.md) runs a coding agent for each assigned ticket.
Its CLI talks to a per-user daemon over a Unix socket. Tickets live in local
SQLite by default, or in [GitHub Issues](slop-bot/docs/github_issues.md).
Start with the [quickstart](slop-bot/README.md#quickstart) to configure a
repository and a harness.

[slop-tickets](slop-tickets/README.md) serves one ticket list to the
slop-bots of several machines: that same SQLite store, behind a network API.

[slop-voice](slop-voice/README.md) is the speech service for slop-bot's
Console: speech recognition and synthesis through providers you choose. It is
being built: Console's [Voice page](slop-bot/docs/web.md#voice) can hold a
conversation through it.

[slop-review](slop-review/README.md) reviews a Git change in a fresh model
session. It runs independently of slop-bot. Give it a file describing the
intended change and run it from the directory you want reviewed.

```sh
slop-review/review.sh --intent /path/to/intent.md > /tmp/review.json
```

The JSON includes a verdict, findings and warnings. The optional
[report client](slop-review/report/) can also send a run to a configured
server.

## Libraries and tooling

| Directory | Contents |
| --- | --- |
| [harness](harness/README.md) | One interface over the coding agents' CLIs (Claude Code, Codex, pi, agy), with a conformance suite, a fake harness and a scripted model for tests |
| [ticketing](ticketing/README.md) | Ticket contracts, the SQLite store, slop-tickets' API and client, and conformance tests |
| [js-components](js-components/) | React UI, authentication, privacy, routing, storage, logging and Storybook support |
| [dev-tools](dev-tools/) | CI project selection, lint, security scans, quality checks, mutation testing, style tools and [gate](dev-tools/gate/README.md), which shares a machine between heavy checks |
| [testdata/go-server-kit](testdata/go-server-kit/) | Shared redirect and privacy fixtures for the JavaScript tests |

See [Contributing](CONTRIBUTING.md) for the workspace setup, tests and
fixture refresh procedure.

## Archive

slop-bot supersedes slop-haus. The [final slop-haus snapshot](https://github.com/lowaa/slop-factory/tree/archive/slop-haus-final)
includes the application, its deployment examples and its build instructions.
