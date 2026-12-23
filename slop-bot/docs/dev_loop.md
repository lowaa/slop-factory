# Lean dev loop

`dev.sh` runs slop-bot natively against an isolated XDG tree, with a fast
test loop and hot reload. It never touches the installed config, state or
socket.

| Command | What it does |
| --- | --- |
| `./dev.sh daemon` | build and run the daemon, rebuilding and restarting it when Go code changes (`entr`) |
| `./dev.sh web` | the kanban UI with hot reload on `127.0.0.1:5173`; `SLOP_WEB_NETWORK=1` opens it to your network |
| `./dev.sh build` | build `bin/slop-bot` in the dev root |
| `./dev.sh test [go args]` | fast `go test` without linters, vet or `-race`; defaults to `./...` |
| `./dev.sh test-race [go args]` | `go test -race` only |
| `./dev.sh watch [go args]` | rerun `./dev.sh test` on Go changes |
| `./dev.sh check` | the full `./test.sh` (linters, vet, race) before pushing |
| `./dev.sh browser ...` | shared browser harness: CDP first, Playwright fallback, desktop + mobile |
| `./dev.sh env COMMAND...` | run a command with the dev XDG dirs and the dev binary on `PATH` |
| `./dev.sh up` / `down` | start or stop services in `dev/compose.yaml`, if one exists |
| `./dev.sh clean` | delete the dev root, if `dev.sh` made it |

`GH_CONFIG_DIR` is pointed at the real `~/.config/gh` when it exists, since
the dev `XDG_CONFIG_HOME` is isolated and workers inherit the daemon env; add
more overrides with `agents.env` in the config.

The dev root is `SLOP_DEV_ROOT` or `~/slop-bot/dev`; override it to keep
several isolated dev installs. Its config is generated on first use at
`$SLOP_DEV_ROOT/config/slop-bot/slop-bot-config.yaml` (local SQLite
ticketing, debug logging, workspace inside the dev root) and is never
overwritten afterwards.

`dev.sh` puts a `.slop-dev-root` file in a dev root that is new or empty, and
`clean` deletes only a folder that has one. Point `SLOP_DEV_ROOT` at a folder
with files of its own and it works, but you delete it yourself. `clean` also
refuses your home folder, the checkout and any folder above them, whatever
the path looks like.

## Driving the dev daemon

Use `dev.sh env` so the CLI resolves the same socket, runtime dir and
tokens as the daemon:

```sh
./dev.sh daemon &                 # foreground in another terminal; hot reloads on Go changes
./dev.sh env slop-bot status
./dev.sh env slop-bot health
./dev.sh env slop-bot ticket list
```

The dev socket is printed by `./dev.sh env slop-bot paths`. The generated
dev config also turns on the team workflow (`workflow.enabled: true`) and
serves the web API on `127.0.0.1:8787` (`web.enabled`, `web.listen`); the
kanban REST API and UI live under `/kanban/`, so open
`http://127.0.0.1:8787/kanban/`, and the console is at
`http://127.0.0.1:8787/manage/`. `http://127.0.0.1:8787/` lists both
([pages](web.md#pages)). The kanban UI lives in `web/`; build it once with
`npm ci` at the repo root and `npm run build` in `web/`, and the daemon
serves it (`web.ui_dir`).
For live UI development run `./dev.sh web` (Vite on `127.0.0.1:5173`,
proxying `/v1` to the daemon) and poke `http://127.0.0.1:5173/`. To use it
from a phone or another computer, run `SLOP_WEB_NETWORK=1 ./dev.sh web`; see
[the page's README](../web/README.md#from-a-phone-or-another-computer) for
which names work and who can then reach it. Set `web.token` in the generated
config if you want everything on the listener to need a password. Stop the `dev.sh daemon`
process to stop both the daemon and its `entr` watch.

## External services

SQLite is embedded (`modernc.org/sqlite`), so the dev loop needs no
database container. If an external service is added (for example a mock
forge or a cache), put it in `dev/compose.yaml`; `./dev.sh daemon` and
`./dev.sh up` bring it up with `docker compose up -d --wait`. Everything
else in the loop stays native so edits reload without an image build.

## Fast tests vs. the pre-push gate

`./dev.sh test ./internal/api` and `./dev.sh watch ./internal/daemon`
give fast targeted feedback with Go's normal test cache. Before pushing,
the repo's gate still applies from the repository root:

```sh
dev-tools/lint/lint.sh --changed
slop-bot/test.sh
slop-bot/scan.sh
slop-bot/quality.sh
```

`./dev.sh check` runs only `slop-bot/test.sh`; use the four commands above
for the full gate.

## Browser checks

The shared harness lives in `dev-tools/browser/`. By default it launches
Playwright's Chromium **headless** in new-headless mode with the host GPU
(ANGLE/GL): no visible windows, no focus stealing. To use a Chrome DevTools
Protocol endpoint instead, set `CHROMIUM_CDP_URL` + `CHROMIUM_CDP_TOKEN` (a
remote headless Chromium, or local `http://127.0.0.1:9222` with
`BROWSER_BACKEND=cdp`); CDP is only tried when explicitly configured. Put
local values in the gitignored repo-root `.env`.

```sh
./dev.sh browser check
./dev.sh browser shot http://localhost:8080 /tmp/ui.png --viewport=mobile --full-page
./dev.sh browser eval http://localhost:8080 '({w: innerWidth, h: innerHeight})' --viewport=desktop
./dev.sh browser test          # smoke spec in desktop + mobile projects
```

UI tests can import `dev-tools/browser/fixture.mjs` and reuse the same
`desktop`/`mobile` viewport projects so every test runs at both sizes.
