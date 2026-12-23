# slop-voice

The speech service for slop-bot's Console: it turns speech into text and
text into speech, through providers you choose. It is a single Go binary.

It is being built. So far it loads its providers, says whether they are
ready, and can change them while it runs. The API that carries audio, the
engines that run on this machine (and the models for them) and the installed
service come next, so there is nothing to talk to yet.

## Run it

```sh
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
slop-voice config check    # validates, and shows where voice data would go
slop-voice serve
slop-voice health          # exits 1 until voice is ready
slop-voice config reload   # applies an edited config to the running service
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
| `models.<name>` | none | a model of your own to install: see [Add a model](#add-a-model) |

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
| `device` | `cpu` | `cpu`, `gpu` or `gpu:<number>`, for models Slop Voice runs itself. No adapter does yet. See [Graphics cards](#graphics-cards) |

**`openai-compatible`** calls `/audio/transcriptions` and `/audio/speech`
under the endpoint, and `/models` to check that it is ready. It asks for
speech as `pcm`, which that API defines as 24 kHz. It downloads nothing.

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
- `remove` refuses a model that the config selects or the service has loaded.
- To repair a damaged model, install it again.
- Only `install` and `update` download anything; the service never does.
  `local_only` doesn't stop them, as no voice data is sent. An interrupted
  download starts again from the beginning.
- With `--json` they print their outcome for a script.

Models are in `~/.local/share/slop-voice/models` (under `$XDG_DATA_HOME` if
that is set). A model behind an endpoint belongs to the server there, and
these commands refuse it.

### Add a model

This version comes with no models. One of your own goes in the config, where
its checksum is required:

```yaml
models:
  my-whisper:
    kind: transcription
    adapter: some-adapter      # the engine that runs it
    licence: MIT               # shown when it is installed
    devices: [cpu, gpu]        # what it can run on; both if left out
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
| `model_not_installed`, `model_damaged` | a model run here lacks its files, or they aren't what was installed |
| `device_unavailable` | a model run here lacks its GPU, or didn't run on it |
| `destination_refused` | a local endpoint led to another machine |
| `rejected`, `bad_response` | the provider answered with an error, or not as its API should |
| `internal` | a bug here or in an adapter |

## Inside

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
could survive, so run it in a child process.

`internal/speechtest` is a stub speech server for tests, and
`internal/modeltest` made-up models and an engine for them.

`./test.sh` lints and tests; `./quality.sh` and `./scan.sh` are the other
gates.
