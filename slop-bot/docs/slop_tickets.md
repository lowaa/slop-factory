# Tickets on a slop-tickets server

Several machines can work from one ticket list. Each runs its own slop-bot,
and all of them use a [slop-tickets](../../slop-tickets/README.md) server. A
ticket is worked by one of them, start to finish.

```yaml
# slop-bot-config.yaml, on each host
host:
  name: den          # different on every host
  provides: [gpu]    # what tickets may need of it
ticketing:
  system: slop-tickets
  url: http://100.64.0.7:7420
```

The token is not in the config. It is in `slop-tickets.token` beside it, or
the file that `ticketing.token_file` names. Only you may be able to read that
file: slop-bot refuses it otherwise. The token goes to the server and nowhere
else. Agents never get it, and only ever talk to their own host's daemon.

## What is shared, and what isn't

The server has the tickets: their comments, blockers, needs and who works
each. Everything else stays on its host: agents, messages, transcripts,
worktrees, reviews, the tech-debt log, settings, and the pools with their
limits.

- A host starts a ticket only if it [provides what the ticket
  needs](concepts.md#where-a-ticket-runs), and has its repos and its harness.
  Otherwise the ticket waits for a host that does, and says why.
- A host claims a ticket before it starts an agent on it. The server gives a
  claim to one host, so two can't work the same ticket.
- A ticket unassigned, or given to someone else, on any host has its agent
  [stopped](concepts.md#unassigning-a-ticket) by the host that runs it.
- `ticket show`, `ticket list` and the browser say which other host works a
  ticket. You can comment on it, block it, resolve its discussion or cancel it
  from anywhere. What is for its agent (`tell`, `ticket move`, `transcript`,
  `attach`) is refused with the host to run it on.
- `status`, `asks` and the inbox are about this host's agents only.
- The [autonomy budget](concepts.md#the-autonomous-loop-and-its-budget) is this
  host's config, but it counts the agent-filed tickets of every host.
- Configure a [repo trigger](concepts.md#repo-triggers) on one host. Each host
  counts for itself, so two would file two tickets. What it files is pinned to
  the host that filed it.
- A [shared ticket](sharing.md#several-machines)'s link to its GitHub issue is on
  the server. The host that shared it keeps the issue up to date.
- [Retention](concepts.md#transcripts-and-retention) never deletes a ticket on
  the server, nor what this host keeps about one.

## While the server is away

- Agents carry on with what they are doing. No new ticket starts.
- `status`, `health` and the browser say so, and since when.
- A change to a ticket is tried again for a few seconds, then refused: "the
  ticket server can't be reached". Nothing was saved, so try it again later. If
  the server may have saved it and its answer was lost, the refusal says that
  instead. Making the same change again within a day is safe: it is done once.
- An agent that has said it is done finishes when the server is back.
- A daemon that starts meanwhile keeps its agents. It goes on by itself once
  the server answers. Nothing needs restarting.

## Add a second host

You need the server's address and a shell on its host.

1. Install slop-bot and what it needs: [prerequisites](dev_setup.md).
2. Sign in to each harness you configure, as you do on the first host. Logins
   aren't shared. For repos on GitHub, `gh auth login`.
3. Clone the repos. Their names under `repos:` must be the ones the first host
   uses, since that is how a ticket names them. The paths can differ. A host
   may have only some of them.
4. Copy your briefing over: `slop-bot paths` shows where it goes. It isn't
   shared either.
5. `slop-bot install`, then `slop-bot health`. Note the `machine` it prints:
   that is this host's id to the server.
6. On the server's host, make its token:

   ```sh
   slop-tickets token create --user <you> --machine <id> --name <host>
   ```

   `<you>` is `user:` in the config, or your login name if that isn't set. It
   has to be the same on every host.
7. Put the token in its file on the new host:

   ```sh
   (umask 077; cat > ~/.config/slop-bot/slop-tickets.token)   # paste it, then Ctrl-D
   ```

8. Set `host:` and `ticketing:` as above, and run `slop-bot doctor`. It checks
   the server and the token. Then `slop-bot service restart`.

To try it, file a ticket for the new host from the first one:
`slop-bot ticket create --title "Say hello" --need host:<name> --assign`.

Tickets the new host had of its own stay in its `tickets.db`, out of use. They
can't be merged into the server's.

## Move one ticket to another host

`slop-bot ticket move <id> --off-host`, on the host that works it, lets another
host that has what the ticket needs take it. Set that first if need be:
`slop-bot ticket set <id> --need gpu`. See [moving a ticket to another
host](concepts.md#moving-a-ticket-to-another-host).

## When you switch a host off

`slop-bot drain --move` on it pauses its agents, then lets their tickets go to
the other hosts with their branches pushed and a handover on each. See
[moving a ticket to another host](concepts.md#moving-a-ticket-to-another-host).

## When a host dies

Its tickets stay claimed, as it may only be asleep. If it is gone for good,
[release its claims](../../slop-tickets/README.md#when-a-machine-dies). Work that
it hadn't pushed is lost with it.

Another host picks up a released ticket within five minutes if its status is
`open`. For one that was `in_progress`, set that first, which also starts it
at once: `slop-bot ticket set <id> --status open`.

If the host does come back, it checks each of its agents' tickets. One nobody
else took is claimed again and carries on. One that another host works has its
agent here stopped, as has one that by now needs what this host lacks. The
worktrees stay, and you are told where to find them.

## Move a host's tickets to a server

The server takes over the whole of a slop-bot's `tickets.db`: ids, comments,
history, blockers and claims. Agents stay where they are, and carry on with the
same tickets. It must be a new server, with no tickets of its own yet.

Upgrade slop-bot and slop-tickets to the same version first. Run these on the
host whose tickets they are, with the server on the same host. For a server
elsewhere, copy the file to it once slop-bot has stopped.

### A dry run

This works on a copy, on another port, while slop-bot runs on.

```sh
dry=$(mktemp -d)
slop-bot health                                  # shows the machine id
slop-tickets backup --db ~/.local/share/slop-bot/tickets.db "$dry/copy.db"
slop-tickets restore --db "$dry/server.db" "$dry/copy.db"
(umask 077; slop-tickets token create --db "$dry/server.db" --user <you> --machine <id> --name <host> > "$dry/token")
slop-tickets serve --db "$dry/server.db" --listen 127.0.0.1:7421 &
slop-bot ticketing check --file "$dry/copy.db" --url http://127.0.0.1:7421 --token-file "$dry/token"
kill %1; rm -r "$dry"
```

`ticketing check` compares every ticket, comment, blocker and claim, and looks
for the ticket of each agent on this host. It changes nothing, prints what
differs and exits 1 if anything does.

### The move

```sh
slop-bot service stop
slop-tickets restore ~/.local/share/slop-bot/tickets.db
(umask 077; slop-tickets token create --user <you> --machine <id> --name <host> > ~/.config/slop-bot/slop-tickets.token)
slop-tickets service start
slop-bot ticketing check --url http://<address>:7420 --token-file ~/.config/slop-bot/slop-tickets.token
```

Restore before you make the token: a restore into a new server brings the
file's own list of tokens, which is empty.

If the check passes, set `ticketing:` in the config, then:

```sh
slop-bot doctor
slop-bot service start
slop-bot status            # the same agents, on the same tickets
```

`tickets.db` stays where it was and is no longer used. Keep it until you are
sure. Until you start slop-bot on the server, going back is only a matter of
not changing the config.

- Repo triggers start counting afresh.
- Automatic deletion of old records is off until you approve it again in the
  browser's settings.

### And back

First let the other hosts finish their tickets, or give them up, and stop them.
A ticket another host still holds can't be worked here afterwards.

```sh
slop-tickets claim list                          # only this host's
slop-bot service stop
mkdir ~/tickets-before && mv ~/.local/share/slop-bot/tickets.db* ~/tickets-before/
slop-tickets backup ~/.local/share/slop-bot/tickets.db
slop-bot ticketing check
slop-tickets service uninstall
```

If the check passes, take `ticketing:` out of the config and
`slop-bot service start`. slop-bot must be at least as new as the server was,
or it won't open the file.

## Upgrades

Upgrade the server first, then each host, in any order.

- A newer server answers older slop-bots. Hosts can stay behind for a while.
- A slop-bot newer than the server may ask for what the server doesn't have.
  That is refused, and says so.
- **Store ids.** A server from before store ids reports none. A newer
  slop-bot on it names new tickets' branches the old way
  (`slop-bot/t<ticket>/`, see [branch names](concepts.md#branch-names)) and
  warns in its log. Those tickets keep the old names after the server is
  upgraded, so upgrade the server first. A host reads the server's id when it
  starts: restart hosts after the server's upgrade.
- **Rehearse a host's upgrade** on a copy of its `state.db`:
  `slop-bot branches --state-db <copy> --check-links` shows, for each live
  ticket, the names it keeps, the branches it is recorded as having, and its
  review links, verified or not. It also shows which links the first hourly
  check would verify, keep or drop. It reads a copy of the file it's given,
  and asks the forge and this host's clones read-only.

`slop-bot upgrade-build` upgrades slop-bot only. The server has [its own
steps](../../slop-tickets/README.md#upgrade). While it restarts, the hosts treat
it as any outage.
