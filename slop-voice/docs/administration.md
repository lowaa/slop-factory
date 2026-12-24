# Administer Slop Voice over its API

The contract for administering a running Slop Voice from Console. The messages
are in `api/proto/slopvoice/admin/v1/admin.proto`; this is who may call them,
what a refusal means and what is never sent.

The [command line](../README.md#change-it-while-it-runs) does the same things on the
machine itself, and needs no key.

Console has [a page for it](../../slop-bot/docs/web.md#look-after-slop-voice).

It covers the health of each provider, the configuration (show, check and
reload), the graphics cards, and the models (install, verify, update and
remove). It doesn't edit the configuration file: do that on the machine, then
check and reload.

## Who may call it

Administration is **off** until a key is made for it on the server:

```sh
(umask 077 && openssl rand -hex 32 > ~/.config/slop-voice/admin-secret)
```

```yaml
admin_secret_file: admin-secret
```

It needs a restart, as `secret_file` does. The service doesn't start if the file
can't be read, is open to other accounts, holds fewer than 32 characters, or
holds the same as `secret_file`.

Every request has to pass all of these, in this order, before anything is read
or done. Each only ever refuses: none stands in for another.

| | Check | Otherwise |
| --- | --- | --- |
| 1 | It has one `Origin`, and that is in `allowed_origins` | HTTP 403, without CORS headers |
| 2 | An admin key is configured | `unimplemented` |
| 3 | It came [over HTTPS or from this machine](#over-https-or-from-this-machine) | `permission_denied` |
| 4 | `X-Slop-Voice-Admin-Secret` has the admin key, compared in constant time | `unauthenticated` |

These never count as the key: the voice secret, a listed `Origin`, a connection
from this machine, or a proxy's word on who is calling, such as
`Tailscale-User-Login`. With no voice secret configured, talking needs none and
administration still needs its own key.

The voice API doesn't accept the admin key in place of its own secret, and its
checks don't change. Only `/slopvoice.admin.v1.AdminService/` allows the admin
key's header in a CORS preflight. Every call is a POST with a body, so another site
can't make one without a preflight. Requests are binary Protobuf only, as for the voice
API: a browser's client needs `useBinaryFormat`.

### Over HTTPS or from this machine

Slop Voice has no HTTPS of its own: Tailscale Serve, on the same machine, does
that and connects to it from there. So a request passes if all of these hold:

- The connection is from a loopback address.
- If it has any `X-Forwarded-*` or `Forwarded` header, it has one
  `X-Forwarded-Proto`, and that is `https`.
- Its `Origin` is `https`, or `http` at `localhost` or a loopback address: a page
  that came over plain Wi-Fi may have been changed on the way.
- It has no `Tailscale-Funnel-Request` header, which means it came from the
  internet.

This is checked before the key, so the answer never says whether a key sent in
the clear was right. A proxy on this machine that takes plain `http` and
doesn't say so can't be told from a local page. Don't put one in front.

A gateway on another machine is refused for now. To allow one would be a change
to who is trusted, and needs its own decision.

### The key in a page

- The user types it. The page keeps it in memory only: never in storage, a
  cookie, an address, a log or an error report. A reload forgets it.
- The page asks for it only in a secure context (`window.isSecureContext`), and
  sends it only to an address that is `https` or this machine.
- It drops the key on `unauthenticated`, and asks again.

## What an answer means

A page goes by the Connect code. The text is for a person, and the detail
(`serverkit.rpc.v1.ErrorDetail`) has a finer code for the log.

| Connect code | Detail | Means | A page |
| --- | --- | --- | --- |
| `unimplemented` | `admin_off` | no admin key is configured | is unavailable, and says how to turn it on |
| `unimplemented` | `unknown_method`, `unknown_field`, or none | this Slop Voice is older than the page | hides what needs that method |
| `permission_denied` | `insecure` | not over HTTPS or from this machine | is unavailable, asks for no key, and points to the HTTPS address |
| `unauthenticated` | `unauthenticated` | the key is missing or wrong. It doesn't say which | asks for the key |
| `invalid_argument` | `invalid`, `request_reused` | the request is wrong, or its `request_id` was another request's | shows a fault of its own |
| `failed_precondition` | `configuration_invalid` | the file is invalid, so the models can't be told | calls `CheckConfiguration` and shows its answer |
| `not_found` | `no_such_job` | the job is forgotten, or never was | calls `ListJobs` and reads the state again |
| `resource_exhausted` | `too_many_jobs` | too many are running | says to wait |
| `unavailable` | `stopping`, or none | the service is stopping, or can't be reached | keeps what it shows, marked as old, and tries again |
| `internal` | `internal` | a bug here | says to look in the service's log |

No method works without the key. To find out where it stands before it has one, a
page calls `GetHealth` anyway, which is always refused, and goes by the refusal:
`unauthenticated` means that administration is on and wants the key. A Slop Voice from before this
API answers in a way that a browser reports as a failed connection, so
one whose `GetReadiness` answers and whose `GetHealth` can't be reached has no
administration either.

A refusal changes nothing. In the service's log it has the method and the detail
code, never a key, right or wrong.

## Jobs

A reload and everything that changes or verifies models can take minutes, so each
starts a job and answers at once.

- **It doesn't depend on the page.** Leaving or losing the connection doesn't stop
  it. `ListJobs` finds it again.
- **Asking twice is safe** with the same `request_id`, for as long as the job is
  remembered.
- **Jobs are in memory only.** The service keeps the last 50 finished, and none
  after a restart. Then `GetJob` answers `not_found`, and an old `request_id` starts a
  new job. Read the models or the configuration again to see what was done.
- **Poll `GetJob`,** about once a second, until the state isn't `RUNNING`.
- A model that fails doesn't keep the others in the job from their turn. The job
  is then `FAILED`, and its outcomes say which.
- A reload is all or nothing: see
  [Change it while it runs](../README.md#change-it-while-it-runs).
- The command line may change things at the same time. Whichever comes second gets
  the failure `busy`.

A configuration file that is missing or can't be read is `configuration_invalid`,
with one problem that has neither a setting nor a line. `ListModels` and the
model jobs take a missing one as empty settings, as the command line does: a
model may well be installed first.

### Failures

Fixed codes. Show one that you don't know as "failed", with the code.

| `ModelOutcome.failure` | |
| --- | --- |
| `unknown_model` | neither the catalogue nor the configuration has it |
| `external_model` | a server behind an endpoint looks after it |
| `selected` | the configuration selects or offers it: see `selected_by` |
| `in_use` | the running service has it loaded: reload first |
| `busy` | something else is installing or removing it |
| `not_installed` | |
| `damaged` | its files aren't what was installed: install it again |
| `download_failed` | |
| `cancelled` | the job was cancelled during this model |
| `internal` | see the service's log |

| `JobFailure.code` | |
| --- | --- |
| `configuration_invalid` | see `problems` |
| `providers_failed` | what a reload would have loaded doesn't work: see `providers` |
| `loading` | the service is still starting |
| `busy` | another reload is in progress |
| `internal` | see the service's log |

## What is never sent

| | Sent instead |
| --- | --- |
| a credential, or the voice or admin secret | whether a profile has a credential |
| the path of any file | nothing |
| an endpoint's path | its host and port |
| a model's download addresses, which can hold a token | nothing |
| vocabulary and pronunciations, which name people and projects | how many there are |
| what is wrong with a setting, which can quote a key pasted there | the setting's name, and the line if known |
| the text of an error from a provider, a download or the system | a fixed code |
| audio, transcripts, replies and summaries | nothing |

`allowed_origins`, `listen` and the `metrics` settings are named in `needs_restart` if
they change, but not shown. `slop-voice config check` shows them.

`api/contract_test.go` holds the schema to this: a new text field fails it until
someone has said there what it carries.

## Change the contract

Only add to it. `api/check.sh` refuses a change that breaks a client built from
main. A page ignores fields it doesn't know and shows an enum value it doesn't
know as unknown. The server refuses a request with a field it doesn't know, so
a new page mustn't assume that an old server did what it asked.
