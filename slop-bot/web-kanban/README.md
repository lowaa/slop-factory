# slop-bot kanban web UI

Lean, dependency-light kanban board for the slop-bot daemon: desktop
columns by workflow stage, a mobile-width layout, ticket CRUD, comments, and
locking of title/body when a ticket is linked to a GitHub issue.

## Appearance

The board follows the system light/dark preference (`prefers-color-scheme`) by
default. The header's **Appearance** control offers System, Light and Dark,
updates the page immediately and remembers the choice in `localStorage` under
`slop-bot.theme` (values `system`, `light` or `dark`, shared with the web
console). If browser storage is blocked the choice still applies for the rest
of the visit. The stored theme is applied by a blocking `theme.js` boot script
before first paint so a reload does not flash the wrong theme; `<html>` carries
`data-theme="system"`, `"light"` or `"dark"`, and both palettes use the
semantic colour tokens in `src/index.scss`.

## Run it

```sh
npm ci                  # once, at the repo root: the UI is one of its npm workspaces
cd slop-bot/web-kanban
npm run dev             # Vite on 127.0.0.1:5173, proxies the daemon's calls to 127.0.0.1:8787
```

`../dev.sh web` does both. Point `VITE_API_PROXY` at a different daemon, or
run the mock API while the daemon is not up:

```sh
npm run mock            # sample API on 127.0.0.1:8787
npm run dev
```

If the daemon config has `web.token`, the browser asks for it: any name, with
the token as the password.

The page calls the daemon's `slopbot.v1` RPCs under `/api`, with a client
generated into `../webapi/gen` (`../webapi/generate.sh`). `src/api.ts` is its
only user. The [daemon's web docs](../docs/web.md#the-kanbans-calls) say which
calls those are. The mocks (`mock/api.mjs`, for `npm run mock` and the browser
tests alike) are built from the same messages.

### From a phone or another computer

The dev server answers only this machine until you open it to the network:

```sh
SLOP_WEB_NETWORK=1 npm run dev      # or: SLOP_WEB_NETWORK=1 ../dev.sh web
```

Then open `http://<address>:5173`, or use the machine's name if it is a plain
one (`mybox`) or ends in `.local`, `.lan`, `.internal` or `.home.arpa`. For
any other name, give the name instead of `1`:
`SLOP_WEB_NETWORK=box.example.net`, comma-separated for more. Export it in
your shell's profile to keep it on.

**Anyone on that network can then use the board, and through it your agents.**
Do this only on a network you trust, or set `web.token` as well. Requests made
by other websites are refused either way, and so are names not listed above:
a website can point a name of its own at your machine.

## The build in the binary

```sh
npm run package         # writes slop-bot/internal/webapi/kanban_dist
```

The daemon serves that build at `/kanban/`, so **commit it with every change to
the page**: `test.sh` fails when it isn't what the source builds. To serve a
build without rebuilding the daemon, run `npm run build` and point `web.ui_dir`
at `slop-bot/web-kanban/dist`.

## With the team workflow off

The board stages its columns by workflow stage while `GetStatus` reports
`workflow` (`workflow.enabled`, or some repo's own `workflow.enabled`, is on),
or while any ticket it shows is in the workflow: one the user put in it, or
one filed on a host whose defaults differ. Otherwise there is no Approved
column, nothing offers to approve or request changes, and a ticket with an
open pull request is under In Review.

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
first, Playwright fallback) and mock `/api/**` per test, so they need no
backend. They start Vite themselves unless `SLOP_WEB_BASE_URL` points at an
already-running preview.
