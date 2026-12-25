# Deploy Slop Voice

Slop Voice runs as a service of your own account, on the machine that runs
Console or on another, such as the one with the graphics card. It needs Linux
with systemd.

1. [Install it](#install)
2. Choose where it runs: [Console's machine](#on-consoles-machine) or
   [another](#on-another-machine)
3. Give it an HTTPS address, with [Tailscale](#https-with-tailscale-serve) or
   [your own gateway](#behind-a-gateway-with-a-sign-in). Browsers give a page
   the microphone only over HTTPS, or on the same machine

## Install

```sh
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
```

Write the [config](../README.md#configure-it), then:

```sh
slop-voice config check       # shows where voice data would go
slop-voice service install
```

`install` writes a systemd user unit, starts it, and has it start at boot. It
refuses, and changes nothing, if the config is wrong, the secret's file can't be
read or something else has the address.

**Running isn't ready.** Models take a while to load, and one may be missing.
`install` says how each part is as soon as the service answers. To wait for
voice, up to a limit:

```sh
slop-voice service install --wait --timeout 5m   # exits 1 if it isn't ready by then
```

A model that is missing doesn't fail an install without `--wait`. The
[reasons](../README.md#readiness) say what to look at.

**With nobody logged in,** a user's services run only if linger is on. `install`
says if it isn't. To turn it on, for everything your account runs:
`loginctl enable-linger`.

| Command | |
| --- | --- |
| `slop-voice service status` | installed, running, ready, and which config. `--json` for a script |
| `slop-voice service restart` | after a change to `listen`, `allowed_origins`, `secret_file`, `admin_secret_file` or `metrics`. The config is checked first. Conversations end, and pages reconnect |
| `slop-voice service stop`, `start` | `stop` lasts until the next boot or login |
| `slop-voice service uninstall` | removes the unit. The config and models stay |
| `slop-voice config reload` | for any other change to the config, without a restart |
| `slop-voice health` | exits 1 until voice is ready |

The service keeps the config's path, `PATH` and `XDG_DATA_HOME` as they were
when you installed it. If one changes, install again, with `--config` for a
config elsewhere. `status` says if this shell keeps its models in another place
than the service does.

**A graphics card.** The service has your account's rights and no more. If
`slop-voice model devices` lists the card but the service reports
`device_unavailable`, your account may lack access to it. On most
distributions that is the `render` group: `sudo usermod -aG render $USER`,
then reboot.

## On Console's machine

Nothing needs opening: leave `listen` as it is, and list each address you open
Console at.

```yaml
allowed_origins:
  - https://desk.example.ts.net
```

To use voice from a browser on that machine alone, that is
`http://127.0.0.1:7842`, and this is all.

A page opened over plain Wi-Fi reaches Slop Voice over the Wi-Fi too, so it
needs `listen: 0.0.0.0:7440`, and Console's Wi-Fi address in the list. It can
play speech, but has no microphone.

## On another machine

Console and Slop Voice never talk to each other. The browser calls both, so
what has to reach Slop Voice is your phone and computers.

- **Over Tailscale,** leave `listen` as it is and
  [serve it](#https-with-tailscale-serve) from that machine.
- **Straight over the Wi-Fi,** set `listen: 0.0.0.0:7440` and let the
  machine's firewall admit your own network to port 7440. Never forward it from
  the router. A page opened over HTTPS can't use this: browsers don't let it
  call a plain `http` address.

`allowed_origins` has **Console's** addresses, not this machine's:

```yaml
listen: 0.0.0.0:7440             # only for the Wi-Fi
allowed_origins:
  - https://desk.example.ts.net  # Console over Tailscale
  - http://192.168.1.20:7842     # Console over the Wi-Fi
```

**There is no password unless you set one.** Whoever can reach the address can
use voice. [Who can use it](../README.md#who-can-use-it) says what that means,
and how to set a secret. Plain `http` is also unencrypted: anyone on the way can
hear what is said. Tailscale encrypts what goes over it.

## HTTPS with Tailscale Serve

The same steps on either machine. Slop Voice gets an HTTPS port of its own.
Console's own address is in
[slop-bot/docs/web.md](../../slop-bot/docs/web.md#https-and-the-network-address-together).

1. Install [Tailscale](https://tailscale.com/download) on this machine and on
   each device you will talk from, a computer at home included, signed in to
   the same tailnet.
2. In the admin console, under DNS, turn on MagicDNS and HTTPS certificates.
   This publishes the machine's full name in the public certificate log.
3. Let your own account manage Serve: `sudo tailscale set --operator=$USER`.
4. Serve it on a port that nothing else has:

   ```sh
   tailscale serve --bg --https=8444 http://127.0.0.1:7440
   tailscale serve status
   ```

5. Put Console's `https://` address in `allowed_origins`, as the browser shows
   it, and `slop-voice service restart`.
6. Open `https://<machine>.<tailnet>.ts.net:8444/readyz` on the phone. It
   answers `"ready":true` once voice is ready.

It keeps running after a reboot. `tailscale serve --https=8444 off` stops it.
Keep Funnel off: it would open voice to the internet. Everyone whom the
tailnet's access rules let reach the port can use it, so check those rules.

**The port is part of the origin.** Console at `https://desk.example.ts.net:8443`
needs exactly that in the list. Only 443 is left out.

### Something else answers on the port

A local Kubernetes (k3s, for one) often takes port 443 on every address of the
machine. It then answers before Tailscale does, with a certificate of its own.
The browser warns about the certificate, or shows `404 page not found`. To see
whose it is:

```sh
curl -sv https://<machine>.<tailnet>.ts.net/ 2>&1 | grep -E 'subject:|issuer:|SSL certificate'
```

Tailscale's has the machine's name as its subject and Let's Encrypt as its
issuer. A subject such as `TRAEFIK DEFAULT CERT` or `Kubernetes Ingress
Controller Fake Certificate` is Kubernetes. Serve on another port, such as
`--https=8443`, and put that port in the address wherever it is written down:
`allowed_origins` here, and `web.external_origin` for Console.

## Behind a gateway with a sign-in

A gateway that signs people in can cover Console and Slop Voice alike, on
one address or two. It has to:

- **Check the sign-in on every request** under `/slopvoice.v1.VoiceService/`,
  the WebSocket upgrade included. A stream is checked only as it opens, which is
  why one lasts 30 minutes at most.
- Pass WebSocket upgrades and the browser's `Origin` through unchanged, without
  buffering, and allow a stream at least 31 minutes.
- Let the browser's sign-in reach both, if they have two addresses. One address
  for both is simpler: send that path to Slop Voice and the rest to Console.

A sign-in is worth little if people can go round it. If the gateway is on the
same machine, leave `listen` on `127.0.0.1`. If it isn't, `listen` has to be
open to it, so let the firewall admit only the gateway, and set a secret:

```sh
(umask 077 && openssl rand -hex 32 > ~/.config/slop-voice/secret)
```

```yaml
listen: 0.0.0.0:7440
secret_file: secret
```

Have the gateway set `X-Slop-Voice-Secret` to it on what it passes on, in place
of any that the browser sent. Every other request is then refused. Between two
machines, plain `http` shows the secret and the audio to anyone on the way: use
Tailscale or another encrypted link.

`/healthz` and `/readyz` need no secret. They say only whether voice is ready.

## Check it

| | Expect |
| --- | --- |
| `slop-voice service status` on its machine | `running: true`, `ready: true` |
| `/readyz` at the HTTPS address, from the phone | `"ready":true`, and no certificate warning |
| with a sign-in, the same from a private window | the sign-in, or a refusal |
| after `slop-voice service restart --wait` | the same again |

| A page says | Look at |
| --- | --- |
| Voice can't be reached | whether the service runs and `listen` lets this device in; whether the page's address is in `allowed_origins`, port included, as a browser doesn't tell a page why another address refused it |
| Voice refused this page | the same list, the gateway's sign-in, or the secret |
| The microphone needs a secure page | open the `https://` address |

**To try a phone's microphone and speaker**, `e2e/phone.sh` serves a test page.
It uses the speech models installed on this machine, or tones without them, and
shows how loud a reply still is to the microphone and how soon it stops when you
talk over it. After steps 1 to 3 of
[HTTPS with Tailscale Serve](#https-with-tailscale-serve):

```sh
npm ci
tailscale serve --bg --https=8445 http://127.0.0.1:7441
slop-voice/e2e/phone.sh https://<machine>.<tailnet>.ts.net:8445
```

Open that address on the phone. Afterwards, `tailscale serve --https=8445 off`.

## Monitoring

Slop Voice has metrics in Prometheus's format at `http://127.0.0.1:7442/metrics`, for
VictoriaMetrics or anything else that reads it, and a dashboard for the Grafana that
you already have. It brings neither of the two.

### Let the scraper in

The metrics have a port of their own, and no password. This machine may always
read them. Any other is refused until its address is listed:

```yaml
metrics:
  listen: 0.0.0.0:7442
  allowed_clients:
    - 192.168.1.30   # the machine that scrapes
    - 10.0.0.0/24    # or a range
```

Then `slop-voice service restart`, and let the firewall admit the same addresses to
port 7442.

- **From a cluster, the address is often the node's,** not the pod's, as most networks
  translate it on the way out. List every node that the scraper may run on. If you list
  the pods' range, any pod can read the metrics.
- **Never put a proxy on this machine in front of the port,** Tailscale Serve
  included. What it passes on comes from this machine, so everybody would be let in.
- The connection is plain `http`. The metrics say when voice is used and how much,
  though never what was said.
- Ask by IP address, or as `localhost`. Any other name is refused, as otherwise a website could have a browser
  on this machine read the metrics for it.

### Scrape it

[`deploy/monitoring/scrape.yaml`](../deploy/monitoring/scrape.yaml) is an example for
VictoriaMetrics' `-promscrape.config`, or for `vmagent`. Put Slop Voice's address in it.
With the VictoriaMetrics operator, the same is:

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMStaticScrape
metadata:
  name: slop-voice
spec:
  jobName: slop-voice
  targetEndpoints:
    - targets: ["192.168.1.20:7442"]
      interval: 15s
```

`up{job="slop-voice"}` is 1 once it works. If it is 0, open the address from the
scraper's machine: a refusal says which setting it is about.

### Import the dashboard

1. In Grafana, have a data source of the type **Prometheus** with VictoriaMetrics'
   address, such as `http://victoria-metrics:8428`. A shared Grafana usually has one.
2. **Dashboards → New → Import**, and upload
   [`deploy/monitoring/slop_voice_dashboard.json`](../deploy/monitoring/slop_voice_dashboard.json).
3. At the top of the dashboard, choose that **Data source**.

After an upgrade of Slop Voice, import the file again and confirm that it replaces the
old one, which it knows by its `uid`, `slop-voice`. That loses changes made in Grafana:
save a copy under another name to keep your own. If your Grafana gets its dashboards from
files, give it this one the same way.

**Slop Voice** chooses between several of them. **Percentiles over** is how much time
each point of a latency chart covers: with few turns a day, choose more.

### What it measures

| From | To | Metric | Target, p95 |
| --- | --- | --- | --- |
| your last sound, hands-free | the turn is over | `slop_voice_server_turn_detection_seconds` | 500 ms |
| the turn is over | its text | `slop_voice_server_transcription_seconds` | 300 ms |
| your last sound | the page sends the prompt | `slop_voice_browser_speech_to_prompt_seconds` | |
| the prompt | the agent's whole reply | `slop_voice_browser_agent_wait_seconds` | none: it is the agent's |
| the reply | a summary to say | `slop_voice_server_summary_seconds` | 1 s |
| the text to say | its first audio is sent | `slop_voice_server_first_audio_seconds` | |
| the text to say | you hear it | `slop_voice_browser_synthesis_to_audio_seconds` | 300 ms |
| the reply | you hear it | `slop_voice_browser_reply_to_audio_seconds` | |
| speech to prompt, and reply to hearing it | together | `slop_voice_browser_overhead_seconds` | 2.5 s, or better 1.5 s |

`server` times are taken here. `browser` times are the page's own, by its own clock, so
they have the network in them. The page sends them when a turn is over. A time that
can't be true is refused and counted in `slop_voice_browser_reports_refused_total`.
Only a turn that nothing held up is timed as a whole: not one where you were asked about
the transcript, or talked as the reply came, or where other speech was in the way.
`slop_voice_browser_turns_total` counts those too, by `outcome`.

A percentile is an estimate between two of a histogram's boundaries. Each target is a
boundary, so the share of turns within it is exact.

| Metric | |
| --- | --- |
| `slop_voice_ready` | 1 when voice can be used, as [`/readyz`](../README.md#readiness) has it |
| `slop_voice_provider_state` | 1 for the state that each `kind` of provider is in |
| `slop_voice_active_streams` | streams open now |
| `slop_voice_sessions_total` | sessions begun, by `input` |
| `slop_voice_streams_ended_total` | by `reason`: `lost`, `silent` and `too_slow` are disconnections |
| `slop_voice_reconnections_total`, `slop_voice_renewals_total` | ways back after a loss, and planned moves to a new stream |
| `slop_voice_utterances_total` | things said, by `input` and `outcome` |
| `slop_voice_utterance_speech_seconds` | how long there was speech in them, without the pauses, by `input` |
| `slop_voice_stray_utterances_total` | [transcripts of what nobody may have said](../README.md#what-to-ask-about), by `input` and `reason`: `brief` or `made_up` |
| `slop_voice_interruptions_total` | replies that you talked over |
| `slop_voice_failures_total` | by `stage` and `reason`, mostly those of [Readiness](../README.md#readiness) |
| `slop_voice_cpu_seconds_total`, `slop_voice_resident_memory_bytes` | by `process`: Slop Voice and the engines it runs, but not an inference server of your own |
| `slop_voice_gpu_busy_ratio`, `slop_voice_gpu_memory_used_bytes`, `slop_voice_gpu_memory_total_bytes` | by `card`, whatever is using it. Only AMD's driver says |

A scrape checks the providers as `/readyz` does, so a scraped service asks an endpoint
for its models about as often as it is scraped. That sends nothing said. A restart begins the counts
again, which `rate` and `increase` allow for.

## Upgrade, and go back

```sh
cp ~/.local/bin/slop-voice ~/.local/bin/slop-voice.old
go build -o ~/.local/bin/slop-voice ./slop-voice/cmd/slop-voice
slop-voice service install --wait
```

If a model runs [here](../README.md#engines), run its engine's script again
before `service install`, so that both are of the same version.

To go back, `mv ~/.local/bin/slop-voice.old ~/.local/bin/slop-voice` and install
again. Slop Voice keeps nothing but its config and models, so there is no data
to restore. An older version refuses a config with a setting that it doesn't
know.

## Logs

`journalctl --user -u slop-voice`, with `-f` to follow. They never have what was
said: see [What it keeps](../README.md#what-it-keeps).

A service that fails is started again after 5 seconds, for as long as it fails.
At boot that is how it waits for a network address in `listen` that isn't there
yet, and the log says `cannot assign requested address` meanwhile.
