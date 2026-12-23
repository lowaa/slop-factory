# slop-voice

The speech service for slop-bot's Console: it turns speech into text and
text into speech, through providers you choose. It is a single Go binary.

It is being built. So far it loads its providers and says whether they are
ready. The API that carries audio, the engines that run on this machine and
the installed service come next, so there is nothing to talk to yet.

## Run it

```sh
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
slop-voice config check    # validates, and shows where voice data would go
slop-voice serve
slop-voice health          # exits 1 until voice is ready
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
```

There are four kinds of provider: `transcription`, `synthesis`,
`speech_detection` and `turn_detection`. Each has its own named profiles, and
`selected` picks one of each, so changing one leaves the others alone. No
adapter does the two kinds of detection yet. They are optional.

| Key | Default | |
| --- | --- | --- |
| `local_only` | `true` | refuse a selected profile that sends data off this machine |
| `log_level` | `info` | `debug`, `info`, `warn` or `error` |
| `selected.<kind>` | none: off | the profile to use |

A profile:

| Key | Default | |
| --- | --- | --- |
| `adapter` | required | `openai-compatible` |
| `model` | required | the model, as the provider names it |
| `endpoint` | required | the API's base URL, `/v1` included. Plain `http` is for this machine, or a private or Tailscale IP address; anything else needs `https` |
| `credential_file` | none | a file with the API key, readable by you alone (`chmod 600`). A relative path is from the config's directory |
| `sends_off_host` | `false` | allow this profile to send data to another machine |
| `voices` | required for `synthesis` | the voices on offer, the default first |
| `timeout` | `30s` | the longest wait for a transcript, or for the next of the speech |
| `device` | `cpu` | `cpu`, `gpu` or `gpu:<number>`, for models Slop Voice runs itself. No adapter does yet. A GPU that isn't there is an error: it never falls back to the CPU |

**`openai-compatible`** calls `/audio/transcriptions` and `/audio/speech`
under the endpoint, and `/models` to check that it is ready. It asks for
speech as `pcm`, which that API defines as 24 kHz. It downloads nothing.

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

No audio and no text. Audio is held in memory with a limit, an utterance until it is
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
synthesis must be ready, and so must a kind of detection you have selected.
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
| `internal` | a bug here or in an adapter |

## Inside

`internal/provider` has the interface for each kind, the reasons, and the
set built from a config. A set never changes: an utterance or a reply takes
the current one and keeps it to its end. `internal/session` holds the audio.
To add an adapter, implement the interface, and register it in
`internal/cli`. Return a `*provider.Error`, never a provider's own text.
`internal/speechtest` is a stub speech server for tests.

`./test.sh` lints and tests; `./quality.sh` and `./scan.sh` are the other
gates.
