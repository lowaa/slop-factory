# gate

`gate <command>` runs a heavy check once this machine has the cores and
memory it needs. It is for a machine that several people or agents share,
where two full test suites at once starve each other and fail on their
deadlines.

It waits until the command's share is free, reserves it, runs the command and
passes its exit code through. There is no daemon, network or database, and it
depends on nothing else in this repo. Nothing here may need it either: no
`test.sh` and no CI job calls it.

```sh
gate slop-bot/test.sh                   # sized by what its last runs used
gate --cpus 8 --mem 10 e2e/run.sh       # containers: say what it needs
gate --expect 85 ./soak.sh -for 85m     # say how long, where it varies
gate --hold gpu ./render.sh             # one run at a time has the GPU
gate --hold gpu --share light ./it.sh   # or this one beside a heavy one
gate --status                           # what is running and waiting
gate --history                          # the last day's waits
gate --history slop-bot/test.sh         # what was learnt for a command
```

## Install

With Go installed, from a checkout:

```sh
cd dev-tools/gate
CGO_ENABLED=0 GOWORK=off go build -trimpath -o ~/.local/bin/gate ./cmd/gate
```

That is one static binary, which can be copied to another machine of the same
kind. `~/.local/bin` must be on `PATH`. The defaults come from the machine;
see [Settings](#settings) to change them.

## Options

| Option | |
| --- | --- |
| `--cpus N`, `--mem GB` | what it needs, instead of what was learnt. More than the budget counts as all of it |
| `--expect MINUTES` | how long it should take, instead of what was learnt. Only for deciding who may start when: it isn't stopped after them |
| `--hold NAME` | wait until no other run holds this name, and [hold it](#one-at-a-time) for the run |
| `--share light\|heavy` | with `--hold`: let one other run [have the name too](#two-at-a-time), if one of the two is light and the other heavy |
| `--all` | the whole budget: only for a run that must be alone, such as a benchmark |
| `--urgent` | go ahead of every run that isn't. `GATE_URGENT=1` does the same, and `--urgent=false` undoes that |
| `--timeout MINUTES` | stop the run after this long (default 120), with exit code 124 |
| `--status` | what is running, then what is waiting, first in line first. `-o json` for other tools |
| `--history [COMMAND]` | the last day's waits by job, or what was learnt for a command run from this directory |

Options come before the command; everything after it is the command's.

Exit codes are the command's own, except 124 (stopped by `--timeout`), 127
(the command couldn't be started), 128 and the signal's number (stopped by a
signal, or 137 for [memory](#the-memory-limit)), 2 (wrong options or settings) and 1 (the ledger can't be used).

A `gate` inside a `gate` runs its command straight away, as its share is
reserved already. With a `--hold` that the outer one doesn't have it is refused:
give it to the outer one. So is one that would hold the name alone, or share it
in another way, inside one that shares it. Stopping `gate` stops the command's whole process group:
SIGTERM, then SIGKILL after 30 seconds. A process that starts a session of
its own gets away. The command runs 5 steps nicer than `gate` itself.

The share is the command's, not what it leaves behind: once the command ends
its share is free, even if a daemon it started lives on. Holding it until
that ended would block the machine for good after one careless test.

## One at a time

`gate --hold gpu <command>` is for something that only one run at a time may
use. It starts once its cores, its memory and the name are all free, and
reserves nothing until then. The name is freed with the run's share, also when
`gate` is killed.

Any name will do, and there is nothing to set up: a name is held by whichever
run gave it, and only keeps out runs that give the same one, letter for letter.
A run can hold one. `--status` shows `holds gpu` or `wants gpu` beside a run.

### Two at a time

Some runs can use the same thing together at little cost, such as a short test
beside a long render. Each says so, and what it is:

```sh
gate --hold gpu --share heavy ./render.sh
gate --hold gpu --share light ./integration_test.sh
gate --hold gpu ./benchmark.sh          # alone, as ever
```

A name is held by one light and one heavy run at most: never by two heavy ones,
two light ones or three runs. A run that doesn't say `--share` holds it alone.
So a run that must be alone needs no change, and a heavy one gets company only
once it says `--share heavy`. What the two do to each other is yours to
measure: `gate` counts their cores and memory, but knows nothing of the thing
they share, such as a graphics card's memory.

A run that could share doesn't join while one that can't share with it is
waiting ahead of it, unless it should be done before the run that has the name.
So give `--expect` where the length isn't known.

`--status` shows `holds gpu (light)` or `wants gpu (heavy)`. `--history` counts
the runs that shared, and for a command shows what each ran beside.

To start sharing on a machine:

1. Update every copy of `gate` on it. An older one refuses `--share`. It takes a
   name that others share for held, so its runs wait for all of them, and nobody
   joins a run of its own: the two can be used side by side.
2. Drop any [`flock`](#moving-over-from-flock) inside the runs. With it the
   second run gets its cores and then waits for the lock.
3. Give the runs that may share their `--share`.

### Moving over from `flock`

`gate flock <lock> <command>` holds its cores while it waits for the lock, and
`flock <lock> gate <command>` holds the lock while it waits for cores. To
replace them while such runs are still about:

1. Install this `gate`. An older one refuses `--hold`.
2. Start new runs with both, the lock inside:
   `gate --hold gpu flock <lock> <command>`. The name keeps the new runs apart,
   and the lock keeps them and the old ones apart. At most one new run at a time
   then holds cores while it waits for the lock.
3. Once nothing takes the lock without the name, in a run, a script or
   somebody's instructions, drop the `flock`: `gate --hold gpu <command>`.

Don't drop it sooner: a run with only the name and one with only the lock
don't see each other. And never put the lock outside, `flock <lock> gate --hold
gpu <command>`: it and a run of step 2 can wait for each other for good.

## How it decides

**Size and length.** A job is a command in a repo: `t12-app` and `t34-app`,
two tickets' worktrees of `app` as slop-bot names them, count as one. It reserves the most that its
last 5 good runs used (cores on average, memory at its peak plus a quarter),
and should take as long as the longest of them. A job it doesn't know gets
the default. Work inside containers belongs to the Docker daemon and can't be
seen, so a run that seems to use next to nothing keeps the default too: give
`--cpus` and `--mem`.

A command whose arguments change each time never has a known length. Give
`--expect`: it lets others use the wait before a big run instead of guessing.

**The budget** is 4/5 of the cores and 5/8 of the memory. A run reserves its
average use, and Go suites burst well above theirs: with every core handed
out, two of them starve each other.

**The line.** Oldest first, with these exceptions:

1. Urgent runs go ahead of the rest, and nobody may delay one.
2. While a caller's running runs hold a quarter of the budget, its waiting
   runs line up behind other callers'. A caller is a Git worktree. So one
   with a queue of long runs can't keep the machine.
3. A run that fits may pass bigger ones ahead of it that don't. Once the
   first of those has waited 5 minutes it is due, and only a run that won't
   delay it may pass: one that is done before it can start, or that fits
   beside it. Only the first due run is protected, as protecting them all
   leaves cores idle.
4. Where nobody knows when the runs in its way end, a due run can hold others
   back for 10 minutes more. Then runs known to take at most 10 minutes, or
   of unknown length, may pass. Runs that passed it don't count as a reason
   for more to: once only they are in its way, nobody passes and it is next.
   So it waits for the longest of them at most.
5. While another run holds the name a run wants, it keeps nobody back, urgent
   or due: it couldn't use the cores. Once the name is free the rules above
   protect it again, and no run they hold back for it may take the name, even
   one that would be done in time.
6. A run that [shares](#two-at-a-time) the name joins the one that has it only if
   that keeps no run ahead of it from the name for longer.

## The memory limit

A reservation is a promise, and a run can break it: a test that allocates
without end once took 49 GB of a 64 GB machine on a reservation of 4. So on
Linux a run may have 3 times what it reserved, at least 8 GB and never more
than the memory budget, and no swap. Past that the kernel kills all of the run
and nothing else. `gate` says that it was stopped for memory, with the limit
and the reservation, and exits with 137. Nothing is learnt from such a run, or
from any that failed: if it needs the memory, give `--mem`.

It is for runaways, not for keeping runs to their share. Files on a tmpfs
count, which `/tmp` often is, though they aren't in what `gate` learns.

What isn't limited:

- **Containers.** They belong to the Docker daemon, not to the run: give them
  limits of their own (`docker run --memory`, `mem_limit` in Compose).
- Anything else the run has another service start, such as a
  `systemd-run --user` unit.

It needs cgroup v2 and a systemd user session. `gate` starts itself again,
with the same pid, through `systemd-run --user --scope`: that scope holds one
control group for `gate` and one, with the limit, for the command. So stopping
the service or scope that `gate` was called from no longer stops the run;
stopping `gate` does. Without cgroup v2 or systemd, in most containers for
one, and on macOS, runs have no limit, and `--status` says so and why.

## Settings

`~/.config/slop-gate/config` (or `$XDG_CONFIG_HOME/slop-gate/config`, or the
file `GATE_CONFIG` names) holds `key = value` lines, with `#` comments. An
environment variable wins over it. Every `gate` on a machine should agree, so
prefer the file, and a wrong setting is an error.

| Key | Environment | Default |
| --- | --- | --- |
| `cpus` | `GATE_CPUS` | 4/5 of the cores |
| `mem_gb` | `GATE_MEM_GB` | 5/8 of the memory; 8 where that can't be read |
| `default_cpus` | `GATE_DEFAULT_CPUS` | 4 |
| `default_mem_gb` | `GATE_DEFAULT_MEM_GB` | 4 |
| `mem_limit_factor` | `GATE_MEM_LIMIT_FACTOR` | 3: how many times its reservation a run's memory may reach; 0 for no limit |
| `mem_limit_min_gb` | `GATE_MEM_LIMIT_MIN_GB` | 8: what any run may have, if the budget is that much |
| `pass_seconds` | `GATE_PASS_SECONDS` | 300: how long smaller runs may pass a waiting one freely |
| `hold_seconds` | `GATE_HOLD_SECONDS` | 600: how much longer it may hold them back on a guess, and the longest known run that may then pass |
| | `GATE_DIR` | `~/.cache`: the ledger is `slop-gates.d` in it |
| | `GATE_LOG` | `~/.local/state/slop-gate/runs.jsonl` |
| | `GATE_URGENT` | `0` |

```ini
# This machine also runs a database.
cpus = 12
mem_gb = 24
```

## Files

**The ledger** has a file per run that is running or waiting, and a mutex.
Each `gate` keeps its own file locked for as long as it lives, so a file
whose lock is free was left by a run that died, and the next one to look
removes it. The directory must be on a local disk.

A `gate` from before `--hold` ignores a run's name, and takes one that waits
for it to be about to start: it may leave cores free for that run. Update every
copy on the machine.

**The log** has a JSON line per finished run. Deleting it only forgets what
was learnt.

Both are shared with the Python script that came before this tool, so the
two can run side by side: don't change the names, locks or fields while it is
in use. The script keeps to the budget but doesn't know exceptions 2 and 4 or
the config file, so set `GATE_CPUS` and `GATE_MEM_GB` for it. A run behind a
plain `flock` on `~/.cache/slop-gates.lock` counts as 8 cores and 8 GB.

`--status -o json`:

```json
{
  "budget": {"cpus": 16, "mem_gb": 40},
  "reserved": {"cpus": 6, "mem_gb": 5},
  "runs": [
    {
      "state": "running",
      "urgent": false,
      "since": "2026-01-02T03:04:05Z",
      "expected_seconds": 240,
      "cpus": 6,
      "mem_gb": 5,
      "hold": "gpu",
      "share": "light",
      "pid": 1234,
      "cwd": "/work/t12-app",
      "command": "./test.sh",
      "note": "pid 1234 in /work/t12-app: ./test.sh"
    }
  ],
  "mem_limit": {"enforced": true, "factor": 3, "min_gb": 8}
}
```

`since` is when it started, or joined the line. `expected_seconds` is `null`
where it isn't known. `hold` is the name a running run has or a waiting one
wants, and is left out where there is none. `share` is `light` or `heavy`, and
is left out where it holds the name alone. Where `mem_limit` isn't enforced, its `reason` says why.

## macOS

It builds, and the line, the reservations and stopping a run work the same
way. What needs Linux:

- Memory isn't measured, so a run reserves the default unless told, and the
  budget is 8 GB: set `mem_gb`.
- A run's memory has no limit.
- When `gate` itself is killed with SIGKILL its share is freed, but its
  command keeps running.

CI only checks that it compiles there.

## Tests

`./test.sh`: lint, `gofmt`, `go vet` for both platforms, then
`go test -race`. The order of the line is tested as a pure function, and by
playing simulated days through it. The rest runs real processes, and ends
with many gates at once that count their own use, apart from the ledger.
The tests of the memory limit are skipped where there is none.

`GATE_SCRIPT=<path> ./test.sh` also runs the tests that pair `gate` with the
Python script, or with an older `gate`. Neither is in this repo, so they are
skipped without it.
