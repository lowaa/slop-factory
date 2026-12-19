# Slop-bot frontend

With Go, git and Node 22.18+ installed, run this from the repository root.

```sh
npm ci && npm run dev -w slop-bot/frontend
```

Use the printed loopback URL. Ctrl-C stops both servers and removes the
temporary home. Vite proxies `/api/`, `/media/` and `/terminal/` to a fresh
daemon with its own SQLite databases, XDG directories, sample repository,
worktrees and OS-assigned ports. Only the exact development Host and Origin
are translated, including on WebSocket upgrades. A media GET without Origin
requires same-origin fetch metadata. The example ticket runs the Pi adapter's
scripted peer. The daemon PATH contains git, the fixture CLI and that peer.

`npm run storybook:slop-bot` runs independently on loopback.

## Checks

Run `npx playwright install chromium` once for local browser tests.
`slop-bot/frontend/test.sh unit` checks types, lint, styles, Vitest and the
Vite build. `slop-bot/frontend/test.sh storybook` checks stories in mobile
and desktop Chromium, including accessibility and control styling, then
runs Playwright against a fresh loopback Vite server. Omit the argument
for both suites. CI runs these through `js-components/test.sh`.

From `slop-bot/frontend`, run `npm run test:e2e` for the integrated Playwright
and proxy tests. Run `npm run test:upgrade` from a full clone after committing.
It builds the pre-web CLI from history and runs its Go-only sparse upgrade
against local HEAD, then repeats the upgrade. Neither test installs a service.

On Linux with unprivileged user namespaces, run the plain HTTP check after
the regular suite has populated the Go cache. The isolated namespace contains
only the loopback device.

```sh
unshare -Urn sh -ec 'ip link set lo up; ip addr add 192.0.2.1/32 dev lo; node --experimental-strip-types e2e/app.e2e.ts --external'
```

## Integration

The app uses the root path. The optional query parameters are `view`
(chat, work, watch, attention, history or settings), `ticket` (a ticket ID in
Work), and `menu=open` for mobile navigation. The desktop layout shows
the same selection beside the list. Scroll positions last for this visit.
Only the appearance preference is saved as user data.

`src/connection.ts` calls the generated [Connect API](../docs/web.md)
and maps capabilities to the shell's rendering model. The warning is
also present in the server's HTML metadata for an unavailable API. Storybook uses
memory history and storage. The MSW response in the retry test is a
synthetic fixture and defines no server endpoint.

The theme selector could move into `js-components/ui` if another host
needs the same system, light and dark options.

## Speech

The standalone controls in `src/speech` work alongside a host's editable
text. Create one provider per mounted session and keep the controls visible
while the microphone can run.

```tsx
const [provider] = useState(browserSpeech);
const speech = useSpeech(provider, insertIntoDraft);
return <SpeechControls speech={speech} text={replyToRead} />;
```

The host chooses the text to read and what to do with a final transcript.
Dictation captures one utterance. It never submits the draft or authorises
an action. Call `speech.stop()` on a target change or key the owner by
session. Hiding or leaving the page, replacing the provider and unmounting
the owner cancel pending and active work. No automatic restart occurs.
Keep one speech owner per window because browser synthesis cancellation
affects the entire queue.

A `SpeechProvider` can offer either capability independently. Supply the
disclosure for each, publish initial and updated voices with a cleanup
function, honour the abort signal immediately, and report start followed
by a final transcript, playback completion or a user-safe failure. Direct
provider methods are internal to the hook. Use its guarded `dictate` and
`read` actions to respect consent, mute and visibility.

Browser recognition can send audio off-device. Consent lasts in memory
for this session only. The browser owns capture and processing. The app
receives text events and never requests a raw stream, saves audio or
controls the provider's retention. Browser synthesis may also send text
off-device. The Speech stories simulate both capabilities and need no
microphone, provider account or daemon.

## Watch

Open Watch to choose a worker. Link directly with `<WatchLink agent={run.agent} />`
from `src/watch_link.tsx` or `/?view=watch&agent=<run ID>`. Keep the run ID even
when its ticket moves to a new worker. The route works for past runs too.

A chat host can mount `<Transcript id={sessionId} source={source} />` inside
a height-constrained pane. Give each session a stable `TranscriptSource`
from `src/transcript_reader.ts`. Its two methods follow the [read
contract](../docs/web.md#read-and-follow) with required cursors and pages
and batches of at most 32 consecutive positions. Respect the abort signal
and allow a separate forward history read while following. Render controls
for sending messages outside this read-only component.

Scrolling up, expanding a result or pressing Pause freezes the displayed
rows while the live cursor advances. Jump to latest resumes following.
The reader retains the last applied cursor and a boundary entry to page
back into evicted history. It keeps at most two pages on screen while
paused and measures the shared page just before the DOM changes. Hidden
tabs suspend reads and resume when visible. An expired cursor replaces
both windows. Leaving the route discards the reader and all its data.
Reloading starts at the newest page. Nothing is saved to browser storage.

### Performance checks

Run `node --experimental-strip-types e2e/watch.e2e.ts` after packaging.
The isolated Pi fixture contains 100,000 numbered Markdown messages.
On local Chromium, from an already loaded shell, one sample was

| Viewport | Open through first page | Load older | Elements after paging | JS heap increase |
| --- | ---: | ---: | ---: | ---: |
| Desktop 1280 × 800, light | 226 ms | 294 ms | 706 | 2.0 MiB |
| Mobile 360 × 720, dark | 235 ms | 291 ms | 706 | 1.9 MiB |

The interaction target for each read is under 500 ms on loopback.
Times include the daemon read and Playwright input through row visibility.
They are diagnostic only. After two pages back and one forward, the test
checks fewer than 1,500 transcript elements and less than 32 MiB additional
post-GC JS heap versus the worker list. These budgets cover this fixture
in a desktop browser with mobile emulation. They exclude daemon memory,
where the current snapshot API reads the full file.

A separate Vitest case streams 100,000 events before a paint and checks
one notification, the last entry and a usable backscroll boundary.
The live window has a 96-row budget (one page, up to one batch of
overshoot and the rows before the next trim). A paused window holds
at most 128 rows including an adjacent history page.
