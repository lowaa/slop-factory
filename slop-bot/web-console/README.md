# Slop-bot frontend

With Go, git and Node 22.18+ installed, run this from the repository root.

```sh
npm ci && npm run dev -w slop-bot/web-console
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
`slop-bot/web-console/test.sh unit` checks types, lint, styles, Vitest and the
Vite build. `slop-bot/web-console/test.sh storybook` checks stories in mobile
and desktop Chromium, including accessibility and control styling, then
runs Playwright against a fresh loopback Vite server. Omit the argument
for both suites. CI runs these through `js-components/test.sh`.

From `slop-bot/web-console`, run `npm run test:e2e` for the integrated Playwright
and proxy tests. Run the files serially so the isolated daemon fixtures
can reuse the first Go build on a cold cache. Each browser test keeps
its own timeout and temporary home.

Run `npm run test:upgrade` from a full clone after committing.
It builds the pre-web CLI from history and runs its Go-only sparse upgrade
against local HEAD, then repeats the upgrade. Neither test installs a service.

### Packaged acceptance

From the repository root run `npm ci`, then `slop-bot/web-console/test.sh`
to compare the fresh Vite output with the distribution and exercise the
desktop and phone stories. Run the following against the same commit.

```sh
cd slop-bot
go test ./internal/cli -run 'TestInstallWeb|TestWebOpen|TestInstallTwiceKeepsTheUsersConfigAndBriefing'
go test -tags cli_only ./internal/cli -run TestNoAppInCLIOnlyBuild
cd web-console
npm run test:e2e
npm run test:upgrade
```

The install tests write temporary units and plists with simulated service
managers. Playwright builds a Go binary with the embedded app and starts
foreground daemons in disposable homes. The release journey starts without
a web section. A CLI-created ticket survives opt-in on an ephemeral loopback
port. From global chat the developer discusses a real scripted worker ask,
answers it, then approves the specific merge wait in a second tab. The
worker publishes evidence on receipt of the go-ahead. No git merge runs.
A touch browser sends feedback, checks the revision produced in response
and retrieves the original after restart. A linked purge must invalidate
the open preview and download while preserving global chat.

For just this journey run
`node --experimental-strip-types --test e2e/release.e2e.ts` here. Set
`SLOP_BOT_SCREENSHOTS` to a private scratch directory for the light desktop
discussion and dark mobile revision. Review both for readable controls,
focus and clipping. Linux CI runs the full suite. The macOS job
runs the same release journey after its Go tests, on `main` or on a pull
request labelled `macos` ([macOS jobs](../../CONTRIBUTING.md#macos-jobs)). Record the build, platform, browser, viewport, Watch
measurements and linked preview and purge times. The latter are diagnostics
for one ticket and two small revisions. Record [physical phone results](../docs/web.md#real-phone-verification)
separately.

On Linux with unprivileged user namespaces, run the plain HTTP check after
the regular suite has populated the Go cache. The isolated namespace contains
only the loopback device.

```sh
unshare -Urn sh -ec 'ip link set lo up; ip addr add 192.0.2.1/32 dev lo; node --experimental-strip-types e2e/app.e2e.ts --external'
```

Run it with `e2e/remote.e2e.ts --external` in place of the app test for the
HTTPS address and the network address at the same time: the daemon listens on
every address of the namespace, behind the HTTPS gateway and beside it. Each
has its own Slop Voice address too.

`e2e/voice_page.e2e.ts` is the [Voice](../docs/web.md#voice) page against
Slop Voice's test build, whose engines need no model and hear what the test
says they do. `e2e/voice_hands_free.e2e.ts` talks to it hands-free, with a
microphone that the test holds and an ear on what the page plays.
`e2e/voice_switching.e2e.ts` changes and makes conversations there, by voice
and by touch. `e2e/voice_naming.e2e.ts` has new ones named after what is asked
in them. `e2e/voice_check.e2e.ts` goes through **Check my setup** at a person's
pace. `e2e/voice_recovery.e2e.ts` takes Slop Voice, the daemon and the
network away from it, and gives them back.

## Integration

The daemon serves the app at `/manage/` (its router's base path), and a
second entry, `landing.html`, at `/`: the landing page that lists the
daemon's web pages ([pages](../docs/web.md#pages)). The app defaults to
global chat. Set `view` to
`chat`, `voice`, `dashboard`, `attention`, `work`, `watch`, `agents`, `debt`, `history` or
`settings`. The work views accept an opaque `ticket` ID.
For example, `/manage/?view=work&repo=demo&status=open&ticket=7` keeps the queue
filters while opening ticket 7. Use `useRoute` and `TicketLink` to preserve
the originating view. The same detail pane becomes full screen on mobile.
`menu=open` opens mobile navigation. Only appearance persists locally.

`src/queries.ts` exports the generated [Connect client](../docs/web.md),
query options and the shared work key. One in-memory QueryClient per app
owns snapshots. Mount other readers under its provider. Invalidate
`workKey` after a successful command. Keep independent streams such as
Watch outside this key and pass their own cancellation signal. The shell
mounts `TicketDetail` by ID even for tickets outside the visible queue.
The Attention view renders the daemon's attention items: open questions,
permissions, discussions, merge waits, stalled workers, unassigned
agent-filed tickets and failing checks of the machine. Tickets put off and
unread messages follow under headings of their own, outside the count. A
failing check carries its own text; the rest name entries in the dashboard's
lists by ID. The page never counts them itself,
so it agrees with `slop-bot status`. Its ticket links retain an opaque item
identifier. CommandProvider keeps inbox drafts and retries across view
changes. Ticket forms keep drafts and retry keys in the tab’s query cache
outside `workKey`. Neither writes private content to browser storage.
No dashboard or detail read starts a turn or acknowledges work.

What the Voice page is doing is decided by one statechart in `src/voice/chart/`: a
region for each thing that goes on by itself, its states, and what each does at
each event. It only decides: what is to be done comes back as effects.
[Its drawing](../docs/voice_chart.md) is made from it.

| Layer | Where | What it does |
|---|---|---|
| Words | `phrases.ts`, `spoken_order.ts`, `held_orders.ts`, `held.ts`, `echo.ts` | What words mean by themselves. No state. |
| Chart | `chart/*_region.ts`, `chart/listening.ts` | What that comes to, by all that goes on. No timers, promises, microphone, network or page. |
| Desk | `voice_desk.ts` | Tells the chart what happens, and carries out its effects: the call, the player, the microphone, timers, chats. |

To change what the page does, find the event in the drawing, and the region that
decides. A new event or effect goes into `chart/desk_chart.ts`: it then doesn't
compile until each state of the regions that name it says what it does there, if
only that it is `ignored`, and the desk carries it out. The time, and all that
the outbox, the settings or `replies.ts` know, comes with the event.

`desk_chart.test.ts` fires every event in every state that can be reached, and
rewrites the drawing with `-u`. It explores in parts, as regions side by side
multiply: a new region gets a part of its own, with the events of others that it
depends on. A rule that is known to be broken is in `src/test/known_faults.ts`,
until it is put right. `chart/statechart.ts` runs the chart, and
`statechart.test.ts` is what any other engine there has to pass.

`desk_walk.test.ts` and `desk_order.test.ts` write out all that comes of 60 long
random walks, to compare before and after a change that should change nothing:
`VOICE_WALK_DIR` and `VOICE_ORDER_DIR` say where to, each with `-u`.

`src/voice/voice_chat.ts` is the only chat interface the voice UI may use: it
lists, makes, opens and follows chats, sends prompts and cancels a named turn.
`DirectChat` implements it on Console's ChatService. Build the adapter once at
startup and pass it down, so that another can replace it. Its rules, on
retries, saved cursors and what may be spoken, are beside each method.
`e2e/voice_contract.ts` holds the tests every adapter must pass, in a browser
against a real daemon. `e2e/voice.e2e.ts` runs them for `DirectChat`.
`Reconnector` keeps its stream and the transcript's going through lost
connections, silence and page suspension.

`src/voice/unconfirmed.ts` keeps the IDs of a prompt on its way in the tab's
session storage, so that a reloaded page can find out whether it arrived. Keep
the prompt's text out of it.

What the Voice page itself obeys is the list of rules in
`src/voice/phrases.ts`. Add a phrase there, and what it does in
`switchboard.ts`.

`useConnection` owns the single activity follower used by the sidebar and
mounted work views. It coalesces notifications, including idle checkpoints,
and resumes after the last batch cursor. An expired cursor requires a fresh
snapshot. Returning to the foreground refreshes the current views and
reopens the stream. History requests 40 terminal tickets per page and
discards inactive pages. The dashboard includes all nonterminal tickets
and at most 10 recent completions. The daemon reads each from an index, so
a refresh costs the same however much finished work is kept.

The insecure HTTP Playwright check above uses a non-loopback address
inside the private namespace. Both integrated runs seed the disposable
SQLite database with 10,000 completed tickets. Storybook uses generated
messages, a private query cache, memory history and memory preferences.

The theme selector could move into `js-components/ui` if another host
needs the same system, light and dark options.

## Speech

The [conversation controls](../docs/web.md#speech-in-conversations) live in
`src/speech/conversation.tsx`. Only the current session owns playback and
recognition. A final transcript can edit a draft or run a local read command.
Only an explicit button activation in the current review can dispatch that
draft. Chat memory keeps its dictated flag through edits and retries. An
answer overlay stays local to the refreshed question review so it cannot
appear in the ordinary Attention send path. Reuse the existing request ID
and turn or question guards for delivery.

Run the integrated case after packaging with
`node --experimental-strip-types --test --test-name-pattern=speech e2e/chat.e2e.ts`.
The browser fixture supplies final results, denial and playback events.
The daemon, SQLite database and scripted harness are isolated.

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
the owner cancel pending and active work. Only an uninterrupted playback
completion can resume a hands-free listening cycle.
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
| Desktop 1280 × 800, light | 317 ms | 302 ms | 706 | 2.0 MiB |
| Mobile 360 × 720, dark | 305 ms | 296 ms | 706 | 1.9 MiB |

The interaction target for each read is under 500 ms on loopback.
Times include the daemon read and Playwright input through row visibility.
They are diagnostic only. After two pages back and one forward, the test
checks fewer than 1,500 transcript elements and less than 32 MiB additional
post-GC JS heap versus the worker list. On return to the list it checks
that the transcript is gone and measures the same heap budget again. These budgets cover this fixture
in a desktop browser with mobile emulation. They exclude daemon memory,
where the current snapshot API reads the full file.

A separate Vitest case streams 100,000 events before a paint and checks
one notification, the last entry and a usable backscroll boundary.
The live window has a 96-row budget (one page, up to one batch of
overshoot and the rows before the next trim). A paused window holds
at most 128 rows including an adjacent history page.

## Remote browser tests

After the setup above, run `npm run test:e2e` here with OpenSSL 3 on PATH.
For just the remote suite, run
`node --experimental-strip-types --test e2e/remote.e2e.ts`. Run the
private namespace check above separately for direct IP HTTP.

The suite uses a fresh packaged daemon and loopback sockets. A TCP relay
models SSH forwarding. A Chromium proxy limits the simulated network to
one fictitious HTTPS target. A temporary key is pinned for that browser
process only. The suite checks device denial, direct backend isolation,
gateway session enforcement, the mobile shell, installability, worker
replacement, media ranges, retry, scripted dictation and interactive WSS
terminal hand-back. Signed-out and direct requests use the actual asset,
upload and terminal paths from the authorised run. A generated Connect client in the
page follows activity and resumes from its cursor after a dropped stream.

This is browser emulation. It does not verify a real SSH server, VPN
policy, public certificate chain, phone installation, hardware keyboard or microphone.
Use the [device checklist](../docs/web.md#real-phone-verification) for
hardware evidence.

## Conversations

Conversations opens the newest unarchived global chat or offers a global
creation form. Opening the app never creates a session or sends a prompt.
Use `/?view=chat&chat=7` to select a conversation. Add `panel=new` or
`panel=history` for creation and search, or `ticket=7` for optional ticket
details. The chat history searches all scopes, including unavailable
workspaces. The sidebar History view still lists completed tickets.

A shell owns one in-memory draft per conversation. Selection survives
navigation through the rail. An unconfirmed prompt retains its action,
target turn and request ID for explicit retry. Editing starts a new
request. Leaving a session cancels its reader and keeps only paused
pages and their scroll offset for backscroll. Reloading drops drafts and
bookmarks. Only the selected ID and view appear in navigation.

The [chat API](../docs/web.md#orchestrator-conversations) uses sparse
message IDs. The transcript treats these as ordered positions, labels
unseen chat activity without subtracting IDs for a count, and applies
turn metadata even on empty checkpoints. The active tail owns the controls
even while older pages are visible.

Pass a `tools` component to `ChatWorkspace` for other draft tools. Its
`ComposerTools` props carry the chat, draft text and edit callback,
pending state and latest assistant text in the live window. The component
unmounts on session change. Keep microphone state
scoped to that lifetime, respect disabled edits and cancel playback on
unmount. This slot grants no permission to submit a prompt or upload.

### Discussing a question

Open a question from a ticket, the dashboard or **Needs attention**. Use
**Discuss with orchestrator** to choose a conversation scoped to that
ticket or create one with a fixed ticket ID. Opening the picker or chat
spends no model turn. Expand the question to inspect the worker context
included with each prompt. Orchestrators retain full developer access.
The request for advice is guidance only.

The discussion route uses `view=chat&ask=5&subject=7` for question 5 on
ticket 7. The optional `chat` selects the session. The independent
`ticket` and `part` parameters open evidence without changing the subject.
Drafts and bookmarks are separate for each conversation and question pair.
**Open chat** switches to that conversation's ordinary draft.

**Review answer** (`panel=answer`) checks the latest dashboard before
showing the developer's answer draft. Only **Send answer** submits it.
**Back to attention** targets `item=ask-5` while the question is open,
then the first remaining question or the inbox. An unavailable question
never inherits a different question's controls. Permissions, merge
approvals and ticket resolutions stay in their own cards.

Orchestrator replies can use Markdown destinations `ticket:7`, `status:7`
and `review:7` for the ticket, its progress and its pull requests, or
`question:5` for an Attention card. The UI builds labels and read-only
navigation from these kinds and positive decimal IDs. No model-supplied
URL or label controls an application action. External links retain the
shared Markdown viewer's scheme and new-tab rules.

## Files

Choose the paperclip to upload files or use the device picker for photos
and videos. Touch devices also offer a camera shortcut. Paste or drop files
into the composer. The draft holds up to eight ordered inputs, including
transfers in progress. Leaving the conversation preserves transfers in
the tab. Removing an input only removes it from the draft. After a lost
upload response, check **Files → My uploads** before uploading again.

**Review or share** opens a draft input. Choose a worker for a private
upload and send it separately. **Files** also lists publications for the
chat ticket or lets you select an active or recently completed ticket in
global and repository chats. For older tickets use **Results** in ticket
details. **Give feedback** targets the publishing worker with the displayed
revision, even if another version appears. Delivery receipts report the
[route at acceptance](../docs/web.md#file-inputs).

The browser requests media metadata before playing the original URL with
native controls. It reads at most 128 KiB for text files. Markdown over
32,768 characters and CSV beyond 100 rows or 40 columns use plain text.
Use a .md, .markdown, .csv or .json title for structured previews. The
current app cannot safely embed PDFs under its content security policy.
Download them to open in a separate viewer. The bounded CSV preview is a
candidate for the shared UI library if another project needs it.

## Worker control

Watch polls the [terminal lookup](../docs/web.md#worker-terminals) while
visible. Only an explicit action imports xterm.js and FitAddon (both MIT),
prepares a socket and attempts to acquire the lease. The service worker
precaches the entry script and its CSS. The terminal chunk loads online.
The packaged page supplies a fresh style nonce for xterm’s runtime styles.
The adapter grants it synchronously during open, before writing any output.

Keep terminal data outside the query cache and the command retry path.
Forward keyboard events and reviewed text only. The emulator’s general
data stream includes replies elicited by untrusted terminal escape sequences.
The terminal has no link or clipboard add-ons. Native paste opens the
same review field as the mobile controls.

Run `node --experimental-strip-types --test e2e/terminal.e2e.ts` after
packaging. The fixture uses the Pi RPC peer, a scripted TUI on a real
PTY, a short lease and a daemon restart. Chromium emulates touch and a
shrinking viewport. Use the device checklist for physical keyboards and
mobile browser behaviour.
