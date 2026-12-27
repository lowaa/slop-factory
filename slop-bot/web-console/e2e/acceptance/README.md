# Voice acceptance

Measures the whole of voice with Slop Voice's real engines: Console's real Voice
page, in a phone-sized Chromium or on a real phone, and a scripted agent, so that
no tokens are spent and a turn's length is the voice's own. CI has no graphics
card or models, so it doesn't run this.

It needs the root's `npm ci`, Slop Voice's engines and models installed
([slop-voice](../../../../slop-voice/README.md#engines)), the `qwen3:4b-instruct`
model at `127.0.0.1:11435`, `pi`, and the recordings of
[accuracy](../../../../slop-voice/accuracy/README.md). Everything runs from a
temporary home on ports 7861 to 7864, beside an installed Slop Voice and Slop-bot.

```sh
cd slop-bot/web-console
run="node --experimental-strip-types --no-warnings"
$run e2e/acceptance/latency.ts /tmp/clips results.ndjson 60   # turns, about 13 s each
$run e2e/acceptance/report.ts results.ndjson
CLIPS=/tmp/clips $run --test e2e/acceptance/checks.e2e.ts
```

`checks.e2e.ts` covers what is kept, what leaves the machine, reloads, voice
going away, and the runs that a person does on a phone. It runs Slop Voice where there is no way to another machine, and reads
how often the kernel was asked for one.

## On a phone

The front is one address for Console and `/acceptance/`, Slop Voice another:

```sh
tailscale serve --bg --https=8453 http://127.0.0.1:7861
tailscale serve --bg --https=8454 http://127.0.0.1:7863
$run e2e/acceptance/latency.ts /tmp/clips phone.ndjson --phone \
  https://<machine>.<tailnet>.ts.net:8453 https://<machine>.<tailnet>.ts.net:8454
```

`LAN=<this machine's address>` before it adds Console and Slop Voice over plain
HTTP on that network, **with no password**. Only a scripted agent is behind them.
A browser gives such a page no microphone, and the page should say so.

`GO=<file>` has the timed turns wait until that file is there. So they can be started
on the phone in the evening, and run once the machine is free.

Open `/acceptance/` at the first address. It links to a short sitting, turns that
need nobody, sentences to read aloud, and the page as it is. Afterwards turn off both ports, by
number: `tailscale serve --https=8453 off`.

## The short sitting

`sitting.json` has its parts, each a link that leads somebody through a few steps:
listening to replies, talking with pauses, softly and from further away, a video of
somebody else talking, and commands. `sitting.js` shows a step at a time over the real
Voice page, with what was sent, held back or asked.

For each step the results count what was sent and held back, apart for the step's own
sentence and for anything else, by whether half of either's words are the other's. They
also have how loud each utterance was, from Slop Voice's log, and whether the browser
says that it evens out loudness. A reply counts for the step in which it begins to be
heard, so the page asks for Next to wait for it.

A step that needs a reply to talk over starts that reply itself: `first` is said to get
it, and the page asks for `say` once the reply can be heard. If it ends before that, the
page has `first` said again. No step may count on speech left from the one before:
people wait for it to end. Rehearse a changed part at that pace, and check that each step
is heard to speak. "I heard nothing" is for a phone that stays silent while the page
says it is playing.

## What is measured

- **A clip stands in for the microphone** in the timed runs, so that the end of
  speech is known. It doesn't go through a real microphone or a room.
- **Each stage** is what `/metrics` gained between two turns. When a clip became
  several turns, which is which can't be told, so those are only in the totals.
- **The driver's clock** is a second one, from the clip's last loud moment to the
  first sound of the reply, less the agent's time. The tone and the words that fill
  a silence are timed apart, from when the request was sent. `AGENT=thinking` and
  `AGENT=slow` have agents that take long enough for words.
- **Results** hold times and counts. Sentences read aloud are scored on the
  machine, and only the number of wrong words is kept. The page shows what was
  heard, so that the reader knows when to go on.
- **Other talk near the phone** is counted as wrong words, as it reaches the agent
  too. The chat shows which words were whose, until the rig stops.
