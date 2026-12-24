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
| `slop-voice service restart` | after a change to `listen`, `allowed_origins`, `secret_file` or `admin_secret_file`. The config is checked first. Conversations end, and pages reconnect |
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
