# slop-bot kanban web UI

Lean, dependency-light kanban board for the slop-bot `/v1` ticket API: desktop
columns by workflow stage, a mobile-width layout, ticket CRUD, comments, and
locking of title/body when a ticket is linked to a GitHub issue.

## Run it

```sh
npm ci                  # once, at the repo root: the UI is one of its npm workspaces
cd slop-bot/web
npm run dev             # Vite on 0.0.0.0:5173, proxies /v1 to 127.0.0.1:8787
```

Open `http://<this-host>:5173` from another device on the LAN. Point
`VITE_API_PROXY` at a different daemon, or run the mock API while the daemon
is not up:

```sh
npm run mock            # sample API on 0.0.0.0:8787
npm run dev
```

If the daemon config has `web.token`, enter it via the UI's settings/token
prompt; the UI stores it in `localStorage.slopToken` and sends
`Authorization: Bearer <token>`.

Production build:

```sh
npm run build           # writes slop-bot/web/dist
```

Point the daemon's `web.ui_dir` at `slop-bot/web/dist` and it serves the UI
on its own origin (same port as `/v1` and `/hooks/github`).

## With the team workflow off

The board follows the daemon's `workflow.enabled`, which `/v1/status` reports
as `workflow`. While it is off, there is no Approved column, nothing offers to
approve or request changes, and workflow stages left over from when it was on
are ignored. A ticket with an open pull request is under In Review.

## Images

An image pasted or dropped into a comment is stored with the ticket's other
files. It counts towards `artifacts.total_bytes`, and goes when the ticket is
deleted or its files expire.

## Checks

```sh
./test.sh               # what CI runs: lint, types, the build, then the browser tests against it
npm test                # the browser tests alone, against the dev server
```

Browser tests import the shared harness in `dev-tools/browser/` (Chrome CDP
first, Playwright fallback) and mock `/v1/**` per test, so they need no
backend. They start Vite themselves unless `SLOP_WEB_BASE_URL` points at an
already-running preview.
