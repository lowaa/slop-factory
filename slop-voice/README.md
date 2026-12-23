# slop-voice

The speech service for slop-bot's Console: it turns speech into text and
text into speech, through providers you choose. It also decides what is said
of an agent's reply, which is seldom the whole of it. It is a single Go
binary.

It is being built. So far it loads its providers and says whether they are
ready. The API that carries audio, the engines that run on this machine and
the installed service come next, so there is nothing to talk to yet.

## Run it

```sh
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
slop-voice config check    # validates, and shows where voice data would go
slop-voice serve
slop-voice health          # exits 1 until voice is ready
slop-voice summarise < reply.md   # shows what would be said of a reply
```

It listens on `127.0.0.1:7440`.

## Configure it

`~/.config/slop-voice/slop-voice-config.yaml` (under `$XDG_CONFIG_HOME` if
that is set), or `--config`. An unknown key is an error, and every problem is
reported at once.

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
    adapter: openai-compatible
    model: kokoro
    endpoint: http://127.0.0.1:8880/v1
    voices: [af_heart, bf_emma]   # the first is the default

summary:
  qwen:
    adapter: pi
    model: qwen3:4b-instruct
    endpoint: http://127.0.0.1:11434/v1
```

There are five kinds of provider: `transcription`, `synthesis`,
`speech_detection`, `turn_detection` and `summary`. Each has its own named
profiles, and `selected` picks one of each, so changing one leaves the others
alone. No adapter does the two kinds of detection yet. They and `summary` are
optional.

| Key | Default | |
| --- | --- | --- |
| `local_only` | `true` | refuse a selected profile that sends data off this machine |
| `log_level` | `info` | `debug`, `info`, `warn` or `error` |
| `selected.<kind>` | none: off | the profile to use |

A profile:

| Key | Default | |
| --- | --- | --- |
| `adapter` | required | `openai-compatible` for speech, `pi` for `summary` |
| `model` | required | the model, as the provider names it |
| `endpoint` | required | the API's base URL, `/v1` included. Plain `http` is for this machine, or a private or Tailscale IP address; anything else needs `https` |
| `credential_file` | none | a file with the API key, readable by you alone (`chmod 600`). A relative path is from the config's directory |
| `sends_off_host` | `false` | allow this profile to send data to another machine |
| `voices` | required for `synthesis` | the voices on offer, the default first |
| `timeout` | `30s`, `10s` for `summary` | the longest wait for a transcript, for the next of the speech, or for a whole summary |
| `device` | `cpu` | `cpu`, `gpu` or `gpu:<number>`, for models Slop Voice runs itself. No adapter does yet. A GPU that isn't there is an error: it never falls back to the CPU |

**`openai-compatible`** calls `/audio/transcriptions` and `/audio/speech`
under the endpoint, and `/models` to check that it is ready. It asks for
speech as `pcm`, which that API defines as 24 kHz. It downloads nothing.

**`pi`** runs the pi coding agent for one turn per summary, against any
endpoint with an OpenAI-style `/chat/completions`. pi must be on `PATH`, in a
version the [harness module](../harness/README.md) has been tested with.
It gets no tools, extensions, project files or logins of yours, saves no
session, and works in an empty directory with a configuration of its own. It
reaches the model only through a relay inside Slop Voice, which adds the key
and refuses a request that offers the model a tool.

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
"The reply is on screen." is said, with what must always be said.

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
said without a model.

The rules know English words and common key formats. They can miss a warning
in unusual words, or a password that looks like an ordinary word, and a model
can still word something badly: read the screen before you act on a summary.

A small local model is enough. The middle of a reply over 8,000 characters is
left out for it, so a server with a context of 4096 tokens has room. What must
always be said is still found in the whole reply.

## What leaves this machine

Nothing, unless you say so twice: `local_only: false`, and
`sends_off_host: true` on the profile. Without both, a selected profile whose
endpoint is another machine, one on your own network included, stops the
service from starting. A profile that is only listed sends nothing, so it
doesn't matter.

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

## Readiness

`GET /healthz` answers while the process runs. `GET /readyz` answers 200 when
voice can be used and 503 when it can't, with each kind's state:

```json
{"ready": false, "components": {"transcription": {"state": "failed", "reason": "unreachable"}}}
```

A state is `unconfigured`, `loading`, `ready` or `failed`. Transcription and
synthesis must be ready, and so must any other kind you have selected.
Providers are asked at most every 5 seconds, and only when someone asks
here.

| Reason | |
| --- | --- |
| `unreachable`, `timeout` | nothing answers at the endpoint, or not in time |
| `unauthorised` | the provider refused the key |
| `credential_unavailable` | the key's file is missing, blank, or readable by others |
| `model_not_found` | the endpoint doesn't list the model |
| `model_not_installed`, `device_unavailable` | a model run here lacks its files or its GPU |
| `destination_refused` | a local endpoint led to another machine |
| `rejected`, `bad_response` | the provider answered with an error, or not as its API should |
| `harness_unavailable` | pi isn't installed, or doesn't start |
| `not_tool_free` | this pi can't be held to text alone, or its version is untested |
| `unconfigured` | a summary was wanted, and no profile is selected |
| `internal` | a bug here or in an adapter |

## Inside

`internal/provider` has the interface for each kind, the reasons, and the
set built from a config. A set never changes: an utterance or a reply takes
the current one and keeps it to its end. `internal/session` holds the audio.
To add an adapter, implement the interface, and register it in
`internal/cli`. Return a `*provider.Error`, never a provider's own text.
`internal/speechtest` is a stub speech server for tests, and `internal/pitest`
a stand-in for pi and its model. `SLOP_VOICE_REAL_PI=1` runs the adapter's
tests against the installed pi too, and `SLOP_VOICE_LIVE_ENDPOINT` with
`SLOP_VOICE_LIVE_MODEL` tries every preset on a real model.

`./test.sh` lints and tests; `./quality.sh` and `./scan.sh` are the other
gates.
