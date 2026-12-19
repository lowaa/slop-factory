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
(chat, work, attention, history or settings), `ticket` (a ticket ID in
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
replacement, media ranges and retry. A generated Connect client in the
page follows activity and resumes from its cursor after a dropped stream.

This is browser emulation. It does not verify a real SSH server, VPN
policy, public certificate chain, phone installation or a working terminal.
Use the [device checklist](../docs/web.md#real-phone-verification) for
hardware evidence.
