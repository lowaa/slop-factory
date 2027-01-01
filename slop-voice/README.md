# slop-voice

The speech service for slop-bot's Console: it turns speech into text and
text into speech, through providers you choose. It also decides what is said
of an agent's reply, which is seldom the whole of it. It is a single Go
binary.

It is being built. It can listen and speak with models on this machine, and
says what matters of a reply. Console's [Voice page](../slop-bot/docs/web.md#voice)
uses it while a button is held, or hands-free.

## Run it

```sh
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
slop-voice config check    # validates, and shows where voice data would go
slop-voice serve
slop-voice health          # exits 1 until voice is ready
slop-voice config reload   # applies an edited config to the running service
slop-voice summarise < reply.md   # shows what would be said of a reply
```

To keep it running, `slop-voice service install`:
[docs/deployment.md](docs/deployment.md) has that, and where to run it.

It listens on `127.0.0.1:7440` until you [let other devices in](#who-can-use-it).

## Configure it

`~/.config/slop-voice/slop-voice-config.yaml` (under `$XDG_CONFIG_HOME` if
that is set), or `--config`, or `$SLOP_VOICE_CONFIG`. An unknown key is an
error, and every problem is reported at once.

```yaml
selected:
  transcription: whisper
  synthesis: kokoro
  summary: qwen

transcription:
  whisper:
    adapter: openai-compatible
    model: whisper-large-v3-turbo
    endpoint: http://127.0.0.1:8000/v1

synthesis:
  kokoro:
    adapter: kokoro               # runs here: see Kokoro below
    model: kokoro
    voices: [bf_emma, af_heart]   # the first is the default
    pronunciations: {kubectl: cube control}

summary:
  qwen:
    adapter: pi
    model: qwen3:4b-instruct
    endpoint: http://127.0.0.1:11434/v1
```

There are five kinds of provider: `transcription`, `synthesis`,
`speech_detection`, `turn_detection` and `summary`. Each has its own named
profiles, and `selected` picks one of each, so changing one leaves the others
alone. The two kinds of detection and `summary` are
optional: without detection, voice is push-to-talk only.

| Key | Default | |
| --- | --- | --- |
| `local_only` | `true` | refuse a selected or offered profile that sends data off this machine |
| `listen` | `127.0.0.1:7440` | the IP address and port. `0.0.0.0:7440` is every address of this machine |
| `allowed_origins` | none | the addresses Console is opened at, exactly. No other page can use voice |
| `secret_file` | none: no secret | a file with a secret that every request must then carry |
| `admin_secret_file` | none: off | a file with the key to [administer it from Console](docs/administration.md), of at least 32 characters |
| `metrics.listen` | `127.0.0.1:7442` | the IP address and port for [monitoring](docs/deployment.md#monitoring) |
| `metrics.allowed_clients` | none: this machine | the other machines that may read the metrics, each an IP address or a range such as `10.0.0.0/24` |
| `log_level` | `info` | `debug`, `info`, `warn` or `error` |
| `selected.<kind>` | none: off | the profile to use |
| `offered.transcription`, `offered.synthesis` | none | more profiles, which [a conversation can choose](#what-a-conversation-can-choose) |
| `defaults` | none | [how a new conversation is spoken](#how-a-new-conversation-starts) |
| `vocabulary` | none | up to 100 names and terms that transcription should expect, such as `[Slop Voice, Tailscale]`. An endpoint is sent them with the audio |
| `models.<name>` | none | a model of your own to install: see [Add a model](#add-a-model) |

A change takes effect on a [reload](#change-it-while-it-runs), but for `listen`,
`allowed_origins`, `secret_file`, `admin_secret_file` and `metrics`, and what is
in the secrets' files: those need a restart.

A profile:

| Key | Default | |
| --- | --- | --- |
| `adapter` | required | `openai-compatible` for speech, `pi` for `summary`, or one that runs [models here](#models): `kokoro` for `synthesis`, `whisper.cpp` or `transcribe.cpp` for `transcription`, `silero` for `speech_detection`, `smart-turn` for `turn_detection` |
| `model` | required | the model, as the provider names it |
| `endpoint` | required, but for models here | the API's base URL, `/v1` included. Plain `http` is for this machine, or a private or Tailscale IP address; anything else needs `https` |
| `credential_file` | none | a file with the API key, readable by you alone (`chmod 600`). A relative path is from the config's directory |
| `sends_off_host` | `false` | allow this profile to send data to another machine |
| `voices` | required for `synthesis` | the voices on offer, the default first |
| `pronunciations` | none | how to say words that the voice gets wrong, for `kokoro`: see [Pronunciation](#pronunciation) |
| `timeout` | `30s`, `10s` for `summary`, `2s` for detection | the longest wait for a transcript, for the next of the speech, or for a whole summary |
| `threshold` | `0.5` | for detection, how sure to be, between 0 and 1: that somebody is speaking, or that they have finished |
| `min_speech` | `100ms` | for `speech_detection`, the shortest sound that is speech |
| `pause` | `200ms` | for `speech_detection`, the silence after which to ask whether the turn is over. It is asked again as the silence goes on, up to 440 ms |
| `max_pause` | `3s` | for `turn_detection`, the silence that ends a turn in any case |
| `device` | `cpu` | `cpu`, `gpu` or `gpu:<number>`, for models Slop Voice runs itself. Detection and `kokoro` are for the CPU alone. See [Graphics cards](#graphics-cards) |

**`openai-compatible`** calls `/audio/transcriptions` and `/audio/speech`
under the endpoint, and `/models` to check that it is ready. It asks for
speech as `pcm`, which that API defines as 24 kHz. It downloads nothing.

**`kokoro`** speaks English with the Kokoro model, on this machine's CPU and
with no server: see [Kokoro](#kokoro).

**`whisper.cpp`** runs its server as a child process that only Slop Voice can
reach, over a private socket. English only so far. It says how sure it is of
each word, so only what wasn't clear is [asked about](#what-to-ask-about).
**`transcribe.cpp`** runs models of other makers, each in a program of its own that only
Slop Voice can talk to. English only so far. Parakeet says how sure it is of each word; a
model that doesn't has more [asked about](#what-to-ask-about). See
[Parakeet](#parakeet-a-further-choice).
**`silero`** and **`smart-turn`** each run their model in a process of their own.

An inference server such as Ollama lets go of a model that hasn't been used for
a while, and the next reply would wait seconds for it. So when a page opens a
conversation, and when somebody speaks after 4 minutes without a summary, the
server is asked for a one-word answer to "Hello." This is for a server on this
machine alone, and takes the model's memory from then on.

**`pi`** runs the pi coding agent for one turn per summary, against any
endpoint with an OpenAI-style `/chat/completions`. pi must be on `PATH`, in a
version the [harness module](../harness/README.md) has been tested with.
It gets no tools, extensions, project files or logins of yours, saves no
session, and works in an empty directory with a configuration of its own. It
reaches the model only through a relay inside Slop Voice, which adds the key
and refuses a request that offers the model a tool.

## What a conversation can choose

Console lets each conversation choose how it is transcribed and how it is
spoken, each on its own. List what it can choose from besides what is
selected:

```yaml
selected:
  transcription: whisper
  synthesis: kokoro
offered:
  synthesis: [cloud-voice, studio]
```

- What is offered is loaded with what is selected, so that a change is
  immediate. Local models take up memory all that time, and a reload has less
  room for new ones beside them.
- A conversation that hasn't chosen uses what is selected. One whose choice is
  down, or no longer offered, is told so. Nothing stands in for it.
- Console is told each profile's name, model, voices, readiness and, if data
  leaves this machine, the host it goes to. It is never told a key, the name of
  a key's file or the rest of an endpoint's address.

### Two Whispers to choose from

`whisper-large-v3-q5` makes fewer mistakes than `whisper-large-v3-turbo` and takes about
twice as long. To let each conversation choose, `slop-voice model install
whisper-large-v3-q5`, add this and reload:

```yaml
selected:
  transcription: whisper
offered:
  transcription: [whisper-full]
transcription:
  whisper: {adapter: whisper.cpp, model: whisper-large-v3-turbo, device: gpu}
  whisper-full: {adapter: whisper.cpp, model: whisper-large-v3-q5, device: gpu}
```

Console then lists "whisper: fast (default)" and "whisper-full: more accurate,
slower". The words after the name are the model's `in_short`, which
[one of your own](#add-a-model) can have too.

Each is loaded once, whoever uses it, and stays loaded. Together they hold 2.4 GB of
graphics memory while nobody talks and at most 2.7 GB, of which the second is 1.6 to
1.8 GB. There is no loading on demand: the first words after a change would wait for
it, and it could fail just then, if something else had taken the memory. To have the
memory back, take the profile out of `offered` and reload.
The full one also takes a reply's echo for "stop" more often.
[accuracy](accuracy/README.md#other-makers-models) says how well each hears.

### Parakeet, a further choice

`parakeet-ultra` gets fewer words wrong than `whisper-large-v3-turbo`, 4.6% and 7.1% of
335 sentences, in about a quarter of the time, and takes less of a reply's own echo for
"stop". But it doesn't always hear a short "stop" that you say, and may write it in another
language. In the first seconds of a reply it misses about one in seven, and Whisper one in
forty: say more than the one word, or press the button. That is why Whisper stays the default. Parakeet needs its own engine:

```sh
slop-voice/engines/transcribe.sh        # needs Docker
slop-voice model install parakeet-ultra # 740 MB
```

Add it beside Whisper, and reload:

```yaml
selected:
  transcription: whisper
offered:
  transcription: [parakeet]
transcription:
  whisper: {adapter: whisper.cpp, model: whisper-large-v3-turbo, device: gpu}
  parakeet: {adapter: transcribe.cpp, model: parakeet-ultra, device: gpu}
```

It holds 0.7 GB of graphics memory. With `device: cpu` it takes about a quarter of a
second for a sentence, and hears far better than `listen-cpu`.
[accuracy](accuracy/README.md#parakeet-ultra) has all it was tested on.

The model is Parakeet Ultra 0.6B by
[Moondream](https://huggingface.co/moondream/parakeet-ultra), made from
[NVIDIA's parakeet-tdt-0.6b-v3](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3).
Both are under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). The file is not
theirs as they published it: handy-computer converted it to GGUF and made its numbers
8 bits.

**Before anything leaves this machine**, the user must agree in Console to the
host and to what is sent. Slop Voice itself refuses a request that doesn't
carry that agreement, for the summariser and for what is `selected` as much as
for what is offered. Pointing the profile at another host asks again. This tells the
user where their words go. It isn't a lock: whoever can use Slop Voice can
agree, and use what you offer at your cost.

### How a new conversation starts

Console keeps each conversation's choices in the browser. `defaults` is what
they are before anyone changes them. All are optional:

```yaml
defaults:
  preset: concise           # these four: see the options below
  verbosity: normal
  tone: neutral
  code: cue
  rate: 1.1                 # 0.5 to 2
  progress: some            # milestones: all, some, or important for none
  sensitivity: normal       # to being talked over: off, low, normal, high
  quiet_hours: 22:00-07:00  # by the listener's own clock
```

A `voice` isn't among them: it is the first of the profile's `voices`.

## What is said of a reply

The reply on screen stays the full record. What is spoken is only for
listening to: it is never sent to the agent and can't start anything.

Fixed rules, in `internal/speakable`, decide the parts that matter, so they
hold whatever the model does:

- **Left out:** credentials, code, commands, diffs, tables, logs, links, and
  what a reply quotes from elsewhere. The model never sees them either. With
  `code: described` it does see code, without credentials, to say what it
  does.
- **Always said:** failures, warnings, blockers and questions. One that the
  summary lacks is added in the reply's own words. When only a table, a log or
  a quote has it, fixed words say that it is on screen.
- **Refused:** a summary that reports an approval, a deploy or the like that
  the reply doesn't, or tells of a failure as good news. A question the reply
  doesn't ask is cut.

A summary that fails, takes too long or is refused isn't tried again. Then
"The reply is on screen." is said, with what must always be said. The log names
the rule that a refused one broke, and not its words: `invented` (it claims what
the reply doesn't), `good_news_alone` (it leaves out that something failed) or
`nothing_left` (nothing in it may be said).

| Option | Values, the default first |
| --- | --- |
| preset | `concise`, `coach`, `pair_programmer`, `status_only` |
| verbosity | `normal`, `brief`, `detailed` |
| tone | `neutral`, `friendly`, `formal` |
| code | `cue` mentions the screen, `described` says what the code does |
| more detail | off. On, for "give me more detail" |

They come with each request and are kept nowhere, so one conversation's never
reach another. Of what an agent writes while it works, only milestones,
blockers, failures, warnings and questions are said. An approval request is
said without a model, and so are a page's own short announcements ("Now in
Release planning."). Those are cut at 200 characters, and credentials and code
are left out of them too.

A page is told what kind of thing comes (`SpeechPrepared`) before its audio,
so it can stop what isn't wanted now. It is also told when a summary failed,
and why. Stopping a playback or leaving ends its summary too.

The rules know English words and common key formats. They can miss a warning
in unusual words, or a password that looks like an ordinary word, and a model
can still word something badly: read the screen before you act on a summary.

**Names for conversations** come from the summariser too (`SuggestNames`). It is
given what was asked first, without credentials, and up to 20 names to keep away
from. It answers with up to three, and Console decides whether one will do. It
runs only with the same agreement as a summary, and nothing of it is kept or logged.

A small local model is enough. The middle of a reply over 8,000 characters is
left out for it, so a server with a context of 4096 tokens has room. What must
always be said is still found in the whole reply.

## Who can use it

**Pages.** A browser can be made to call this service by any site that is
open in it. So each request must say which page it is from, and that page must
be in `allowed_origins`. List every address you open Console at, as the
browser shows it, with no path and no slash at the end:

```yaml
allowed_origins:
  - https://desk.example.ts.net      # over Tailscale
  - http://192.168.1.20:7842         # over the Wi-Fi
```

There is no wildcard. A request from any other page, or with no `Origin`, is
refused, one from a page on this service's own address included.

**Devices.** This check doesn't stop a program, which can claim to be any
page. Anyone who can reach the address can use voice: they can make this
machine transcribe and speak, though they can't hear or read your
conversations. That is the choice made for a home network and a tailnet, where
nothing asks for a password. The service says so once, in its log, when it
listens beyond this machine with no secret. Let a firewall admit only your own
network, and never forward the port from the router.

**A secret** is there for a network you trust less. Put one in a file that you
alone can read and name it in `secret_file`. Every request to the voice API
must then carry it in an `X-Slop-Voice-Secret` header. A page can't add that
to a WebSocket, so this needs a gateway that adds the header, and that removes
one a browser sends. Tailscale Serve can't add headers. `/healthz` and
`/readyz` stay open.

```sh
(umask 077 && openssl rand -hex 32 > ~/.config/slop-voice/secret)
```

## On a phone, and across the house

A browser gives a page the microphone only over HTTPS, or on the same machine.
At `http://192.168.1.20:7842` you can listen but not talk, from a phone and
from a computer alike. [docs/deployment.md](docs/deployment.md) gives Slop Voice
an HTTPS address, on Console's machine or another, with no password or behind a
gateway's sign-in.

## A conversation

The page opens one two-way stream, over a WebSocket, that carries audio only:
chat stays between the page and Console. The schema is
`api/proto/slopvoice/v1/voice.proto`, and the browser's side is
[`js-components/voice`](../js-components/voice).

- **A stream lasts 30 minutes.** A gateway checks who is calling only as a
  stream opens, so one mustn't last for ever. The page opens the next at 28
  minutes and moves to it when nobody is speaking, with nothing for you to do.
  If somebody is speaking at 30, the stream gets a minute more.
- **Neither side runs far ahead.** The server sends at most 2 seconds of speech
  that hasn't been heard, so stopping it is immediate. A page whose microphone
  audio is 2 seconds behind ends the stream, rather than let it build up.
- **Silence is noticed.** Each side says something every 5 seconds, and lets
  go after 20 without a word from the other.
- When a stream ends, however it ends, its audio is dropped and whatever was
  being transcribed or said is cancelled.

### How the microphone is used

A page says which as it opens the stream:

| Mode | An utterance is | Needs |
| --- | --- | --- |
| push-to-talk | what is said until the page ends it, pauses and all | |
| hands-free | one turn. At each pause, turn detection decides from how it was said whether the speaker has finished or is only thinking | both kinds of detection |
| dictation | a piece of a longer text, cut at a pause. It goes on until the page ends it | `speech_detection` |

- **Dictation is text for the user to edit.** It is never a turn, so the page
  mustn't act on it.
- **Discarding** drops what is being said, and no transcript of it follows.
- If detection fails, the page is told that nothing can be heard. It doesn't
  fall back to guessing where a turn ends, or to another provider.

- **The page leaves the microphone's input level alone.** With automatic gain
  on, a desktop browser moves the system's own level. As a reply played it went
  down, which made the user 8 dB quieter just when they had to be heard over it,
  and it stayed there. Left alone, they were as loud throughout, within 3 dB.
  Speech needs no raising: at -35 dB it is written down as well as at any other
  level ([accuracy](accuracy/README.md)).

### Talking over a reply

Hands-free, someone may talk while a reply is being said. The page falls silent
as soon as it hears `speech_started`: it drops what is left of that reply,
ignores any of it that comes later, and keeps other replies until the user has
finished. It never cancels an agent's work, which Slop Voice knows nothing of.

While a reply can be heard, and for half a second after, it takes more than
usual to be taken for the user: what the browser's echo cancellation leaves of
the reply is speech too, only quieter. The page sets how much more:

| Sensitivity | Louder than | For at least |
| --- | --- | --- |
| `off` | never | |
| `low` | -34 dB | 300 ms |
| `normal`, the default | -39 dB | 200 ms |
| `high` | -48 dB | 150 ms |

"Stop" is over sooner than that. So speech as loud but shorter, from 90 ms, is
transcribed too, with nobody told, and is taken for the user only if all of it is
an order to be silent: "stop", "cancel", "quiet", "be quiet", "silence", "shush",
or "stop talking" and the like, and the engine is sure enough of it: 0.25
while the reply comes back clean, and 0.6 for 10 s after another sound as loud, as
that may be its echo.

If the reply has those words in it ("it", "be" and "please" aside), or one that sounds
like them, such as "stopped", "top", "start" or "step", it may be the reply's own echo. Then it has to be -20 dB or
louder and 0.6 sure, as somebody at the microphone is, and one of these has to hold:

- The reply had gone on for 3 s with no speech and no noise of 90 ms or more over it
  above the sensitivity's level, and no other sound as loud came in the 10 s before.
- The reply hasn't just read out such a word, and the only other sounds as loud in
  those 10 s were orders like it, none of them refused in the 1.1 s before: people wait
  longer to say it again, and scraps after an echo don't.
- It was said again: at least as many like it were refused since the reply began as
  the reply can have read out such words, all of them 0.9 sure, and this one too. Each
  echo is of a word of its own, so one of them was the user's. But for those orders,
  the 3 s and the 10 s have to have been as quiet as above.

Otherwise the reply goes on, and "stop talking" said slowly, or a tap, ends it.

"Just" is from 0.3 s before the word was played to 1 s after it, as a phone takes a
while to sound it. Kokoro tells where each word is in its speech, and the page how much
of that it has played. It is a guess, and so any such word counts that the fastest voice
can have read since the reply began, if the voice doesn't tell (another adapter, or an
engine from before `engines/onnx.sh` built one that does), if the page has said nothing
for a second, or if the browser doesn't say how far behind the device is, or says more
than 0.5 s, as some Bluetooth speakers are.

At most four are transcribed at once and then one every two seconds, and one is dropped
as soon as somebody talks for longer. A profile that sends voice off this machine is
never used for it. The log has numbers alone:

- `a short order was heard over a reply speech=128ms level_db=-31 after=210ms sure=0.87 clean=true still=true into=6.4s delay=40ms own=none rule=usual`:
  `sure` is how sure the engine was of the words, on
  [a scale of its own](accuracy/README.md#a-word-said-alone) for Parakeet, `clean` is that no other sound as
  loud came in the 10 s before, `still` that no
  speech or noise did for 3 s of the reply, `into` how long the reply had gone on, and
  `after` is from the end of the word. `delay` is how far behind the browser said the
  device is, and `own` how long after the reply's own such word it was said, the nearest
  one, less than 0 if before: `none` if it has none, and either is `unknown` if nobody can
  tell. `rule` is `timing` if it counted only because it is known when the reply said the
  word, and else `usual`
- `a short sound over a reply was left alone speech=160ms level_db=-15 why="not sure" sure=0.41 clean=false still=false into=2.1s`
- `a short sound over a reply was left alone speech=192ms level_db=-16 why="in the reply" sure=0.98 clean=true still=false into=2.2s echoes=1 before=0 near=1 timed=true lacks=quiet delay=40ms own=900ms`:
  `echoes` is how many such words the reply can have read out by then, `near` how many
  of them just now, `timed` that this was known and not guessed, `before` how
  many orders like it were refused since it began, and `lacks` what it took to count
- `a short sound over a reply was left alone speech=128ms level_db=-18 why="not speech" likely=0.43`:
  `likely` is the most like speech that the detector found any 32 ms of it, from 0 to 1.
  It takes the profile's `threshold`, 0.5 unless set

`why` says what to look into when "stop" did nothing:

| `why` | The sound |
| --- | --- |
| `too quiet` | was speech, but under the sensitivity's level |
| `not speech` | was loud enough, but not speech to the detector |
| `too short` | was speech for less than 90 ms |
| `other words` | was written down as something else |
| `not sure` | was written down as an order, with `sure` under 0.25 if `clean`, else 0.6 |
| `in the reply` | was an order that the reply has in it too, or a word like it, and it lacked what `lacks` says |
| `too many`, `dropped`, `failed` | wasn't written down: the limit was reached, somebody talked on or the engine failed |
| `not local` | would have had to leave this machine |

`lacks` is the first of these that it lacked:

| `lacks` | The order |
| --- | --- |
| `loud and sure` | was under -20 dB, or under 0.6 sure |
| `no other sound` | came within 10 s of another sound as loud that wasn't such an order |
| `quiet` | came in the first 3 s of the reply, or within 3 s of speech or a noise that wasn't such an order |
| `surer` | was under 0.9 sure |
| `more than its echoes` | can be an echo, as `before` is less than `echoes` |

The first five of a kind that isn't written down are logged for each reply, and then
`more short sounds over a reply were left alone count=7 why="not speech"`.

The log says how long each interruption took, from hearing the user to silence:
`a reply was talked over silent_after=44ms`. That has one more trip over the
network in it than the silence took. The aim is under 200 ms. A Bluetooth
speaker adds its own delay, which nobody can measure from a page.
[accuracy/README.md](accuracy/README.md#talking-over-a-reply) has what each
sensitivity lets through.

### What to ask about

A transcript carries doubts: words to check with the user before acting. They
are commands that are hard to undo (merge, delete, deploy and so on) and
ticket or pull request numbers, when the engine wasn't sure it heard them, and
a number that was corrected while speaking ("234, no, 235"). So is a bare
"yes" that wasn't heard clearly, as it may be the answer to a question. An
engine that doesn't say how sure it is counts as not sure, so all of them are
marked, except a bare "yes". A number that a hard-to-undo command names is
marked even when the engine was sure, as it can be sure of a wrong one. The
page must ask. Slop Voice itself acts on nothing.

An engine also makes words up. Given a scrap of talk or a cough, Whisper writes
"Thank you", as so many videos end, or its hints from the vocabulary. Then the
doubt is about the whole transcript:

| Doubt | When | Modes |
| --- | --- | --- |
| `BRIEF` | up to 0.4 s of speech, or 0.7 s for a word alone: "stop" may have been heard as "start". Common answers ("yes", "stop") need only 0.25 s, unless the engine was guessing | hands-free |
| `MADE_UP` | a stock phrase, or only names from the vocabulary, however long | hands-free and push-to-talk |

A transcript also says how long there was speech in it, and how loud: a
hands-free page can tell its user from someone further away by that. The log has
both numbers, never the words.
[accuracy/README.md](accuracy/README.md#words-that-nobody-said) has what the
limits come from.

## Kokoro

```sh
slop-voice/engines/onnx.sh          # once: the engine
slop-voice model install kokoro     # 375 MB
```

Then select it as above, and reload. The voices are Kokoro's own English ones,
which `internal/models/catalogue.yaml` lists. The first letter is the accent
(`a` American, `b` British) and the second `f` or `m` for a female or a male
voice. There is no Australian one.

It speaks a reply piece by piece, so that the first words are heard while the
rest is being made. Interrupting stops the piece that is being made too. It
doesn't run on a graphics card: on a Radeon the sound came out damaged.

### Pronunciation

Numbers, dates, versions, paths and names such as `fooBar` are first turned
into words. Each word is then looked up in `pronunciations`, in a list of
technical terms that comes with Slop Voice
(`internal/pronounce/corrections.yaml`) and in Misaki's dictionaries. A small
model, Sayso, guesses what is in none of them.

An entry is a word, and either other words that sound like it or Kokoro's
phonemes between slashes:

```yaml
pronunciations:
  nginx: engine ex
  GIF: /ʤˈɪf/
```

A word in small letters, or with only its first one a capital, stands for
itself in any case; one like `US` only for itself. A word that is written the
same for two sounds ("read", "lead") is sometimes said the wrong way.

### Licences

None is copyleft. Slop Voice contains none of these files: they are downloaded
when you install them.

| | Licence |
| --- | --- |
| Kokoro 82M v1.0, and its ONNX form | Apache-2.0 |
| Misaki's dictionaries | Apache-2.0 |
| Sayso | Apache-2.0 |
| ONNX Runtime, and its Go wrapper | MIT |

By its authors' account, Kokoro was trained on public domain and openly
licensed audio, and on synthetic speech from commercial providers that they
don't name. Whether those providers' terms allowed that isn't known. eSpeak,
which Kokoro is often used with, is GPL and isn't used here.

## Change it while it runs

`slop-voice config reload` has the service read its config again and load
what has changed. An utterance being transcribed, or a reply being spoken,
finishes with the providers it began with. The next one uses the new ones, in
the same conversation. A reply that starts after the reload has the new
voice, even if the question came before it.

If anything is wrong, nothing changes: the command says why and exits 1, and
the service goes on with the config and models it has. That covers an invalid
config, a model that is missing, damaged or won't load, a graphics card that
isn't there, and a new or changed endpoint that isn't ready.

- `listen`, `allowed_origins`, `secret_file`, `admin_secret_file` and `metrics`
  stay as they were at the start.
  If one has changed, the command says that it needs a restart.
- What hasn't changed isn't loaded again, so another voice doesn't disturb
  transcription. An edited `credential_file` and an updated model are changes.
- The new models are loaded beside the old ones. If there isn't memory for
  both, the reload fails. To make room, first reload with that kind off.
- It is about the running service only. After a failed reload, put the config
  right before the next restart, which would start with what the file says.

## Models

These commands look after the models that Slop Voice runs itself. They work
whether or not the service is running.

```sh
slop-voice model list                # models, presets, what is installed
slop-voice model install <name>...   # models or presets
slop-voice model verify [name]...    # checks files against their checksums
slop-voice model update [name]...    # installs newer versions
slop-voice model remove <name>...
slop-voice model devices             # graphics cards
```

- **Installing isn't using.** `install` prints what to put in the config. The
  service uses the model after that and a reload.
- `update` puts the new version beside the old one. The service changes over
  at the next reload or restart. The old version is deleted once nothing uses
  it, by the next `update` or `install`.
- `remove` refuses a model that the config selects or offers, or that the
  service has loaded.
- To repair a damaged model, install it again.
- Only `install` and `update` download anything, here or over the
  [administration API](docs/administration.md); the service never does by itself.
  `local_only` doesn't stop them, as no voice data is sent. An interrupted
  download starts again from the beginning.
- With `--json` they print their outcome for a script.

Models are in `~/.local/share/slop-voice/models` (under `$XDG_DATA_HOME` if
that is set). A model behind an endpoint belongs to the server there, and
these commands refuse it.

### Add a model

Slop Voice comes with [Kokoro](#kokoro) and with models to listen with. One of
your own goes in the config, where its checksum is required:

```yaml
models:
  my-whisper:
    kind: transcription
    adapter: some-adapter      # the engine that runs it
    licence: MIT               # shown when it is installed
    devices: [cpu, gpu]        # what it can run on; both if left out
    in_short: faster           # beside its name where a conversation chooses
    # voices: [a, b]           # for synthesis, all it has
    files:
      - name: model.bin
        url: https://example.com/model.bin
        size: 1624555275
        sha256: 0123...        # 64 hex digits
```

A name that is also built in means yours. The built-in ones are in
`internal/models/catalogue.yaml`, in the same form, with presets.

### Graphics cards

`gpu` is the card with the most memory, which on many machines isn't the
first: the processor may have a small one of its own. `gpu:<number>` is a card
as `slop-voice model devices` numbers them, by their place on the PCI bus. If
the driver doesn't tell how much memory a card has, and there are several,
plain `gpu` is refused.

A card that isn't there is an error, and so is an engine that ends up on
another card or the CPU. Nothing falls back to the CPU.

### Engines

Models here run in a process of their own, so that one that crashes fails
the call it was on and no more: it is started again for the next. An engine
is built from this repo, with Go, a C compiler and curl:

```sh
slop-voice/engines/onnx.sh         # ONNX Runtime, for kokoro and both kinds of detection
slop-voice/engines/whisper.sh      # whisper.cpp, for transcription. Needs Docker too
slop-voice/engines/transcribe.sh   # transcribe.cpp, for Parakeet. Needs Docker too
```

Build them again after an upgrade, and then `slop-voice service restart`: a reload keeps
a model that hasn't changed, with the engine it has. An older engine still works, but may
not do all that this version asks of it. The log says `provider loaded kind=synthesis ...
times_words=true` if Kokoro's tells when each word is said, which hearing "stop"
[over a reply](#talking-over-a-reply) goes by.

They go in `~/.local/share/slop-voice/engines` (under `$XDG_DATA_HOME` if that
is set). To listen with a graphics card, for example, build the first two, then
`slop-voice model install listen-gpu`, and select what it prints. `listen-cpu` is
for a machine without one. [accuracy](accuracy/README.md) says how well each
hears.

ONNX Runtime is pinned at 1.28.0. Its later builds for Linux report usage to
Microsoft unless told not to. Slop Voice tells it not to in any case, and a
test checks that it opens no connection and writes no file.

whisper.cpp and transcribe.cpp use the graphics card through Vulkan, and need its loader
(`libvulkan.so.1`) to start even on the CPU. That each runs on the right card is
checked by whose memory the kernel says it holds, which works for AMD's and
Intel's open drivers. With a driver that doesn't tell, such as NVIDIA's own,
`gpu` is refused: use `cpu`.

## What leaves this machine

Nothing, unless you say so twice: `local_only: false`, and
`sends_off_host: true` on the profile. Without both, a selected or offered profile whose
endpoint is another machine, one on your own network included, stops the
service from starting. A profile that is neither sends nothing, so it
doesn't matter.

- The user must [agree in Console](#what-a-conversation-can-choose) as well.
- A local profile's connections are checked again as they are made, so a name
  that turns out to lead elsewhere is refused.
- Redirects aren't followed, and proxy settings in the environment are
  ignored.
- One provider never stands in for another. If the selected one fails, that
  is an error.

**What it can't see:** a server on this machine may itself pass data to a
cloud (an LLM proxy, or a local server offering cloud models). Set
`sends_off_host: true` on such a profile, so that `local_only` refuses it.

## What it keeps

No audio and no text. A reply and its summary are held in memory until the
request ends, and pi's directory, which never has either in it, is removed
when the service stops. Audio is held in memory with a limit, an utterance until it is
transcribed and speech until it is played. It is overwritten and let go when
the turn is finished, interrupted, disconnected or fails. Go and the
network stack make short-lived copies of their own that can't be overwritten,
and the system may swap memory to disk.

Logs have the kind, profile, duration and a fixed reason for each call, and
never what was said, a key or a provider's own words. That makes a failing provider
harder to diagnose from here: look in its own log.

Metrics have counts and times alone, under labels whose every value is on a fixed
list: no text, no model's or voice's name, and nothing that tells one person or
conversation from another. A page sends how long the parts of each turn took, for
them.

## Readiness

`GET /healthz` answers while the process runs. `GET /readyz` answers 200 when
voice can be used and 503 when it can't, with each kind's state:

```json
{"ready": false, "components": {"transcription": {"state": "failed", "reason": "unreachable"}}}
```

A state is `unconfigured`, `loading`, `ready` or `failed`. Transcription and
synthesis must be ready, and so must any other kind you have selected.
Providers are asked at most every 5 seconds, and only when someone asks
here or reads the [metrics](docs/deployment.md#monitoring).

| Reason | |
| --- | --- |
| `unreachable`, `timeout` | nothing answers at the endpoint, or not in time |
| `unauthorised` | the provider refused the key |
| `credential_unavailable` | the key's file is missing, blank, or readable by others |
| `model_not_found` | the endpoint doesn't list the model |
| `engine_not_installed` | the program that runs a model here is missing: see [Engines](#engines) |
| `engine_failed` | it crashed, or couldn't do its work. It is started again for the next call |
| `model_not_installed`, `model_damaged` | a model run here lacks its files, or they aren't what was installed |
| `device_unavailable` | a model run here lacks its GPU, or didn't run on it |
| `destination_refused` | a local endpoint led to another machine |
| `rejected`, `bad_response` | the provider answered with an error, or not as its API should |
| `harness_unavailable` | pi isn't installed, or doesn't start |
| `not_tool_free` | this pi can't be held to text alone, or its version is untested |
| `unconfigured` | a summary was wanted, and no profile is selected |
| `internal` | a bug here or in an adapter |

[Monitoring](docs/deployment.md#monitoring) has the same as metrics, and shows how
quickly voice answers.

## Inside

`internal/listening` decides what of the microphone's audio is an utterance,
in each mode. `internal/doubt` finds what to ask about in a transcript.
`internal/provider` has the interface for each kind, the reasons, and the
set built from a config. A set never changes: an utterance or a reply takes
the current one and keeps it to its end, and a provider is closed once no set
in use has it. `internal/session` holds the audio; give it the service, not a
set, so that a reload reaches it. `internal/service` loads and reloads,
`internal/models` installs, and `internal/devices` finds the graphics cards.
`config reload` reaches the service by `internal/control`, a Unix socket in
`$XDG_RUNTIME_DIR/slop-voice` (or `~/.local/state/slop-voice`) that only your
account can open.

To add an adapter, implement the interface, and register it in
`internal/cli`. Return a `*provider.Error`, never a provider's own text. One
that runs a model here has a `Load`, which gets the checked files and the
card's PCI address, and says where it really runs. A native engine can crash
its whole process on a bad model or when memory runs out, which no reload
could survive, so run it in a child process: `internal/child` starts one that ends
with the service, and `internal/onnx` runs an ONNX model in one. Give each
provider an engine of its own, so that one crashing on a new model leaves the
others alone.

`SLOP_VOICE_REAL_ONNX=<directory>` runs the tests of the ONNX engine that need
the library, from where `engines/onnx.sh <directory>` put it. CI sets it too.

With `SLOP_VOICE_REAL_KOKORO=<directory>` too, an installed Kokoro's own, its
tests have every voice speak and compare how technical terms are said with
`internal/kokoro/testdata/terms.txt`. After a change to the corrections, set
`SLOP_VOICE_UPDATE_TERMS=1` to write that file, and read what changed.

`internal/transcribecpp` is the adapter for transcribe.cpp, which is only a library:
`engines/transcribe_host.c` is the program around it, and `wire.go` says what goes between
the two. The engine is given the card's PCI address, says itself if it isn't there, and the
kernel is asked as well. What a model says of how sure it is differs from one to the next,
and `sure.go` makes one scale of it, with another for a word said alone: before you add a
model, look there and at [accuracy](accuracy/README.md#how-sure-parakeet-is).
`SLOP_VOICE_REAL_TRANSCRIBE=<directory>` runs its tests of the installed program, and the
[accuracy tests](accuracy/README.md) those that need a model.

`internal/kokoro` is the adapter for Kokoro, `internal/spoken` turns text into
words, `internal/pronounce` words into phonemes and `internal/sayso` guesses.
`internal/kokorotest` is a made-up Kokoro for tests.

`internal/speechtest` is a stub speech server for tests, `internal/modeltest`
made-up models and an engine for them, and `internal/pitest` a stand-in for pi
and its model. `SLOP_VOICE_REAL_PI=1` runs the adapter's tests against the
installed pi too, and `SLOP_VOICE_LIVE_ENDPOINT` with `SLOP_VOICE_LIVE_MODEL`
tries every preset on a real model.

`internal/adminapi` serves the administration API, whose contract is
[docs/administration.md](docs/administration.md): who may call it, and what of
the server's state goes into a message. `internal/manage` does the work, for it
and for the commands alike, and runs what takes long as jobs. Its results are
codes: the commands and the page each have their own words for them.

`internal/metrics` has every metric and serves them on a port of their own. A new
one belongs on the dashboard in `deploy/monitoring` too: a test holds the two
together. `e2e/monitoring/run.sh` shows the dashboard, imported by hand into a real
Grafana, with what a real VictoriaMetrics scraped from a conversation in a browser.
CI doesn't run it, so run it after changing either. `SCREENSHOTS=<dir>` keeps a
picture.

`internal/voiceapi` serves the stream. `internal/voicetest` is an engine that
needs no model, which only `cmd/slop-voice-test` has.

`./test.sh` lints and tests; `./quality.sh` and `./scan.sh` are the other
gates. `e2e/test.sh` drives the page in a browser, and then runs
`e2e/install/run.sh`, which installs the service under systemd in a container
and calls it from there and from another. After a change to the
schema, run `api/generate.sh`.
