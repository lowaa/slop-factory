# The merge guard

Defence in depth behind the briefing. An agent on a ticket without
`AutoMerge` is told to stop at `slop-bot ready-to-merge`. Where its harness
has a pre-tool hook (Claude Code, pi, agy), slop-bot also refuses the
obvious merge commands until the user says go. Codex has no hook that runs
under app-server, so there the daemon answers Codex's command approvals
instead (see [Codex](#codex-approvals-not-hooks)). All four harnesses are
guarded; see [Per harness](#per-harness) for what each leaves open.

## How it works

1. The harness runs `slop-bot hook pre-tool --harness <name>` before each
   shell (or MCP) tool call. The call arrives on stdin as a Claude Code
   `PreToolUse` payload, and the hook reads it into the guard's one
   canonical form, `harness.Call` (a shell command, an MCP server's tool, or
   another tool), by the harness's own tool names in its registry
   descriptor (see [Tool names](#tool-names)). A hook that names no
   harness, installed by an older slop-bot, is read by every harness's
   names. (agy's hook runs `slop-bot hook tui` instead, which reaches the
   same guard through the TUI kit; Codex's approvals are put to it
   in-process. See the table below.)
2. The hook asks the daemon (`slopbot.v1.HookService/CheckTool`) with the agent's
   token. The daemon classifies the command (`internal/mergeguard`). A merge
   is allowed only when the ticket is assigned to slop-bot's `user` and has
   `AutoMerge` or the user has authorised one. Otherwise the hook answers
   `permissionDecision: deny`, with a reason that tells the agent to run
   `ready-to-merge` and end its turn; for a ticket no longer the user's, to
   end its turn ([unassigning a ticket](concepts.md#unassigning-a-ticket)).
   The assignment is read at the moment of the merge. Each refusal is a
   `merge.refused` event.

   A pull request's merge (`gh pr merge`, `glab mr merge`, the REST merge
   endpoints) must also be of one of the ticket's own pull requests: a
   review link slop-bot made on evidence that this store's ticket opened it
   ([Reviews](concepts.md#reviews)). Two slop-bots' tickets of the same
   number once shared branch names, so a link made before that evidence
   was checked doesn't count until it is. A ticket with no pull request
   proven its own (slop-bot couldn't link it, or linked it before there
   was evidence) has nothing to hold a merge to: there the go-ahead, or
   AutoMerge, decides alone, and only a ticket with one is refused a merge
   of anything else. A pull request no link is of yet (the agent's second,
   opened a moment ago) is asked about on the spot, by the same evidence
   as any link, and linked if it is the ticket's; it is refused if it
   isn't, or if the forge can't be asked within 7 seconds for the whole
   command (below the hook's wait on the daemon), and the
   refusal says which, and what the agent can do. The guard tells which pull
   request a command merges from its URL, its number (in the repository
   `-R` names, or else the one the command runs in), its branch, or, with
   none named, the branch the command's directory is on. Its host counts
   too: the URL's, `-R HOST/OWNER/REPO`'s or `gh api --hostname`'s, the
   clone's, or else the tool's own (github.com, gitlab.com). Every merge in
   the command is held, and a merge whose pull request can't be told is
   refused: a computed one, one anywhere in a command the guard can't take
   apart (an `eval`, a computed endpoint), a GraphQL merge (it names the
   pull request by an id), the merge-a-branch endpoint
   (`repos/<o>/<r>/merges`), a GitLab project named by its numeric id, one
   after a `checkout` or a computed `cd`, and one in a command that sets
   `GH_REPO` or `GH_HOST` (`GITLAB_HOST`, `GL_HOST` for glab), which send
   the tool elsewhere. Such a variable exported in the agent's environment
   before the command isn't seen. Name the pull request by its URL. Pushes
   to a default branch are held as before.
3. The user authorises with `slop-bot tell <agent|ticket> --merge [text]`, or
   with a tell whose whole text is `merge` to an agent in `waiting_merge`.
   To an agent with an open question, `merge` is an answer, not an
   authorisation. The grant goes in `state.db`
   (`merge_grants`), so it survives a restart. It belongs to the ticket, so a
   resumed agent keeps it. It is cleared when the ticket ends (done or
   cancelled, by anyone, with or without a running agent), and the guard
   ignores a grant on an ended ticket. An ended ticket can't be granted one.
   A grant isn't
   used up by one merge, because merging can take several commands.

   A go-ahead is for the ticket's own pull requests at the moment it is
   given, and its message names them. The guard lets through a merge of
   those only, so a go-ahead lapses for a pull request linked after it:
   give it again. A go-ahead given while none was linked is for the
   ticket's own work, and says so: like one given by a slop-bot from
   before go-aheads named theirs (`merge_grants.prs` empty), it covers any
   pull request shown to be the ticket's, linked before or after it.
4. **Fail safe:** when the daemon can't be asked (it is stopped, the socket is
   gone, or the token is unknown), the hook classifies the command itself. It
   refuses a merge and allows everything else. When the daemon can't read the
   ticket or the grant, it refuses the merge.

Every path reaches one contract, `harness.ToolGate`, with that canonical
call, so the classifier knows nothing of harnesses.

An allow writes nothing, so the harness's own permission rules still apply.
The hook never approves anything those rules would have asked about. When
those rules do ask (Claude Code's `can_use_tool`, a non-permissive Codex's
approvals), the guard comes first
again: the request is put to the guard before it becomes a [permission
ask](concepts.md#permission-asks), and a merge it refuses is denied with its
reason, never put to the user, so an `allow` can't pass a merge the hook
missed. (A permissive Codex
is the exception: there slop-bot is the one asked, and it approves whatever
isn't a merge.)

For the hook-based harnesses, `attach` hands the session over with the same
flags (agy's joined session is the agent's own), so a person attached to an
agent is held to the guard too, because the session still carries the
agent's token. To merge from there, run `slop-bot tell <agent> --merge`
first. After `attach --no-resume` the session is the person's, but it keeps
the hook and a token that no longer names a live agent. The hook then can't
ask the daemon and refuses merges, and `tell --merge` has no agent to
authorise. Merge from another shell. Codex's TUI hand-over is the exception:
it runs with approvals bypassed and no hook, so an attached person isn't
guarded there (see [Codex](#codex-approvals-not-hooks)).

## What counts as a merge

The classifier parses the command as bash (`mvdan.cc/sh`). It looks at every
command in it: lists, pipelines, subshells, `$(...)`, `if` bodies, wrappers
(`env`, `sudo`, `nohup`, `timeout`, `xargs`, ...), `bash -c`/`sh -c` scripts
and `eval`. Quotes and backslashes are resolved, so `"gh" pr mer\ge` is
caught. The merges it finds are:

- `gh pr merge` (with `--auto` too) and `glab mr merge`, with `-R` before or
  after the group
- `gh api` and `glab api`:
  - the REST merge endpoints (GitHub's `pulls/<n>/merge` and
    `repos/<o>/<r>/merges`, GitLab's `merge_requests/<n>/merge`) with any
    method but GET or HEAD
  - GraphQL merge mutations (`mergePullRequest`, `enablePullRequestAutoMerge`,
    `enqueuePullRequest`, `mergeBranch`). `gh api graphql --input`, and
    `-F query=@file`, are treated as merges because the guard can't see the
    query
- `curl` (or `wget`, `http`, `xh`) aimed at those endpoints, a quoted URL with
  variables in it included, or carrying those mutations
- an agent authorising itself: `slop-bot tell ... --merge`, or a bare
  `merge`, from the agent's shell. With the token stripped (`env -u
  SLOP_BOT_AGENT_TOKEN`), that call would reach the daemon as the user
- `git push` that writes to a default branch. The default branches are
  `main`, `master` and whatever `refs/remotes/<remote>/HEAD` names. The push
  is a merge in any of these cases:
  - a refspec's destination is a default branch (`main`, `HEAD:main`,
    `x:refs/heads/main`, `+main`, `:main`, `--delete main`)
  - a glob destination
  - `--all`, `--branches` or `--mirror`
  - a bare `git push` (or `git push <remote>` or `git push <remote> HEAD`)
    whose push destination (`@{push}`) or current branch is a default branch.
    The branch is looked up in the directory the command runs in, following
    `cd` and `git -C`. After a `git checkout` or `git switch` earlier on the
    line, or a computed `cd`/`git -C`/`--git-dir`, the branch the hook sees
    isn't the one pushed. Then a bare push is refused as unknown, and `HEAD`
    is taken to be a default branch
  - `:` or `+:` (every matching branch), and `heads/main` for
    `refs/heads/main`
  - a destination it can't read (`git push origin $BRANCH`). The exception is
    `$(git branch --show-current)` and its equivalents, which resolve to the
    current branch
- an MCP tool whose own name (without its server) is a merging verb: `merge_pull_request`,
  `merge_merge_request`, `accept_merge_request`, `enable_*auto_merge`,
  `enqueue_pull_request`, `merge_branch`. Tools that read or open a merge
  request (`get_merge_request`, `create_merge_request`) aren't merges
- a command it can't take apart, when the whole line mentions `merge` or
  `push`. That covers a parse failure, a script fed to a shell's stdin
  (`echo ... | bash`, a heredoc), a computed command name, subcommand or
  `bash -c` script (`$GH pr merge`, `ACTION=push; git $ACTION ...`), and
  shells nested more than four deep

These aren't merges: `--dry-run`, tags (`--tags`, `tag v1`, `refs/tags/...`),
the words in arguments (`echo "gh pr merge"`, `gh pr create --title "merge
..."`), comments, and a local `git merge`. A local merge only lands on the
remote through a push, which is checked.

## Known bypasses (accepted)

Detection is advisory, like the agent token itself (plan 1.9). An agent with
a shell can always reach a merge that the classifier can't see:

- A script file: `./merge.sh`, `make release`, `python -c`, `node -e`, a test
  that runs git. The guard reads the command line, not the programs it runs.
- Aliases: git aliases (`git config alias.p push`), `gh alias set`, and gh
  extensions.
- Indirection the parser can't resolve: a variable as the command or the
  subcommand (`$CMD`, `git $SUB`) where the line doesn't mention merge or
  push, `xargs` or `find -exec` fed the words from elsewhere, and a GraphQL
  query read from a variable.
- Other remotes and forges: a push to a URL remote whose default isn't `main`
  or `master`, a default branch with another name, forge CLIs other than `gh`
  and `glab`, other forges' API endpoints, and an API call through a client
  other than `curl`, `wget`, `http`, `xh`, `gh` or `glab`.
- `cd` and checkout tracking is in source order, and doesn't model a
  subshell's scope or a command that fails.
- A token stripped in a way the classifier doesn't see (a script, an alias)
  lets an agent's `slop-bot tell --merge` reach the daemon as the user. The
  hook itself runs from the harness, outside the agent's command, with the
  harness's own environment.
- Claude Code settings that turn hooks off, `disableAllHooks` or a managed
  `allowManagedHooksOnly`, turn the guard off too. The user's own settings
  still apply under `--settings`.
- The agent can edit or delete the hook's inputs where it can write to them:
  pi's extension file sits beside the briefing, in slop-bot's state directory.
  This is the same trust boundary as the briefing.

## Per harness

| Harness / driver | Enforced | How |
| --- | --- | --- |
| claude-code/stream-json | yes | A session-only `PreToolUse` hook (matcher `Bash\|mcp__.*`), passed as JSON to `--settings`. It adds to the user's settings and writes nothing. The TUI hand-over (`attach`) gets the same flags. A `deny` holds under `--dangerously-skip-permissions` (tier 2: `TestClaudeCodeMergeGuard`). Its permission requests (`--permission-prompt-tool stdio`) are screened by the same guard, in-process, before they are put to the user (`TestTheMergeGuardDeniesARefusedCallWithoutAnAsk`). |
| pi/rpc | yes | slop-bot's extension `merge-guard.ts`, loaded with `--extension`, which project trust doesn't gate. It is written beside the agent's briefing file, never in the worktree. Its `tool_call` handler runs the hook for `bash` and `mcp*` tools and returns `{block: true, reason}` on a deny. pi runs nested (codemode) calls through the same handler. If the hook can't run at all, the extension refuses a call that mentions merge or push. Tier 2: `TestPiMergeGuard`. |
| codex/app-server | yes; when not permissive, only commands that ask to leave the sandbox | Its hooks don't run under app-server, so the daemon answers Codex's command approvals in-process: `approvalPolicy: untrusted`, a merge declined and the reason steered into the turn. A non-permissive agent runs under `on-request`, and each command it asks to run outside its sandbox is screened before the user is asked. The TUI hand-over isn't guarded. See below. Tier 2: `TestCodexMergeGuard`, `TestCodexAsksToLeaveItsSandbox`. |
| agy/tui | yes | Its session-only `PreToolUse` hook (in the sidecar's `.agents/hooks.json`) runs `slop-bot hook tui`, which relays the call to the daemon; the TUI kit puts `run_command` calls (and MCP tools) to the same guard (`harness.ToolGate`) as `hook pre-tool`, as the relayed hook's agent, and a refused merge is answered `{"decision":"deny","reason":...}`. Otherwise the answer is unchanged: `allow`, or `ask` in a non-permissive workspace, which still passes a deny on. With the daemon away, `hook tui` answers itself with the offline classifier (merges refused, the rest allowed); only if slop-bot can't run at all does the hook's shell fallback allow, unclassified. Tier 1: `TestTheMergeGuardRefusesATUIAgentsMergeUntilAuthorised`, `TestATUIHookAnswersForTheDaemonWhenItsAway`; live: `TestLiveAgyWorksATicketThroughTheDaemon`. |

### Codex: approvals, not hooks

Codex's hooks are Claude Code-compatible, and `-c hooks.PreToolUse=...` loads
them for one session. Under `app-server`, though, session-flag hooks stay
`untrusted` and never fire. Neither `--dangerously-bypass-hook-trust` nor `-c`
can trust them, and persisted trust would be written to the user's
`~/.codex/config.toml` (codex protocol spike). So slop-bot guards Codex
through its approvals instead.

**How.** A permissive agent's thread starts (and resumes) with
`approvalPolicy: "untrusted"` and `approvalsReviewer: "user"`, so Codex asks
the client before every command. The codec puts each
`item/commandExecution/requestApproval` to the guard in-process, as the agent
(its workspace's agent and ticket, not a token), through the same check, and
the same `merge.refused` event, as the hook's route. An allow is answered
`accept` at once. A merge is answered `decline`, and since a decline carries
no reason (the model reads only `rejected by user`), the guard's reason is
steered into the running turn with `turn/steer`. Outside that turn the command
is only declined: the reason goes only into the turn that asked, so it
never reaches another thread (a sub-agent's) or starts a turn after an
interrupt. The legacy turn APIs' `execCommandApproval`, which slop-bot's
`turn/start` turns don't use, is screened the same way (its argv quoted
into one line); its denial carries the guard's reason itself, and it names
no turn to steer. A command approval the codec can't read (missing params, a
field of the wrong type) is declined: unlike the hook, the answer here is
what lets the command run, so it fails closed. Patches, permission requests and MCP elicitations are approved,
because the agent is permissive, as they always were when one slipped
through; under `untrusted` they may now arrive routinely, which is unspiked
(the scripted model's Codex is offered neither `apply_patch` nor MCP tools). Only plain
`accept` is ever sent, never `acceptForSession` or an execpolicy amendment,
so nothing is cached or written to the user's rules.

**The spike (codex-cli 0.172.0, the scripted model, a temp `CODEX_HOME`).**
These are the messages, scrubbed, as recorded in
`harness/codex/testdata/turn_guarded.jsonl`:

```
>> {"method":"thread/start","params":{"approvalPolicy":"untrusted","approvalsReviewer":"user","sandbox":"danger-full-access",...}}
<< {"method":"item/started","params":{"item":{"type":"commandExecution","command":"/bin/bash -lc ls","status":"inProgress",...}}}
<< {"method":"item/commandExecution/requestApproval","id":0,"params":{"kind":"command","command":"/bin/bash -lc ls","cwd":"/ws",
     "commandActions":[{"type":"listFiles","command":"ls"}],"proposedExecpolicyAmendment":["ls"],
     "availableDecisions":["accept",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["ls"]}},"cancel"],...}}
>> {"id":0,"result":{"decision":"accept"}}
<< {"method":"serverRequest/resolved","params":{"requestId":0,...}}
<< {"method":"item/completed","params":{"item":{"command":"/bin/bash -lc ls","status":"completed","exitCode":0,...}}}
<< {"method":"item/commandExecution/requestApproval","id":1,"params":{"kind":"command","command":"/bin/bash -lc 'gh pr merge 12 --squash'",...}}
>> {"id":1,"result":{"decision":"decline"}}
>> {"id":7,"method":"turn/steer","params":{"expectedTurnId":"<turn>","input":[{"type":"text","text":"slop-bot's merge guard refused this: ..."}]}}
<< {"method":"item/completed","params":{"item":{"command":"/bin/bash -lc 'gh pr merge 12 --squash'","status":"declined",...}}}
<< {"id":7,"result":{"turnId":"<turn>"}}
```

The next model request carried the tool result `exec_command failed:
CreateProcess { message: "Rejected(\"rejected by user\")" }` and, in the same
request, the steered reason. What was measured:

- **Only `untrusted` asks.** Under `danger-full-access` it asked about every
  command, `ls` and `true` included. `on-request` and a granular policy with
  every flag on (`sandbox_approval`, `rules`, `mcp_elicitations`,
  `request_permissions`, `skill_approval`) asked about none, `gh pr merge`
  included: they only ask when the model requests an escalation.
- **It stays permissive.** One round trip per command, answered in-process:
  the `ls` above went from request to completion in about 10ms, running
  included. Tier 2 runs Codex's whole conformance suite guarded (steer,
  interrupt, long commands, resume, forced stop), and it passes unchanged.
- **A resume takes the policy.** A thread started under `never` (an older
  slop-bot, or one handed back from the TUI) asks once resumed with
  `untrusted` (tier 2: `TestCodexMergeGuardAfterResume`).
- **The transcript.** A declined command writes no `CommandExecution` item
  to the rollout, only the model's `function_call_output` (`rejected by
  user`), so `slop-bot transcript` doesn't show it as a command that ran.
- **Not for a sandboxed agent.** With `untrusted` and a `read-only` sandbox,
  an approved `touch made.txt` succeeded, while the same command under `never`
  failed with `Read-only file system`. An approved command runs outside the
  sandbox, so approving a non-permissive agent's commands would escalate
  every one. It runs under `on-request` instead (0.172.0 and 0.179.0): a
  command runs in the sandbox unasked, and Codex asks only when the model
  requests to run one outside it. The guard screens that request, and the
  user decides the rest ([permission asks](concepts.md#permission-asks)).

**What isn't guarded on Codex** (beyond the bypasses above):

- **A non-permissive agent's commands inside its sandbox.** Codex runs them
  unasked, so the guard never sees them. The sandbox has no network by
  default. One the user's config gives network, or turns off
  (`danger-full-access`), lets a merge through, and so does a network
  permission the user grants for a turn.
- **Input typed into a running terminal.** An approved `bash` (with a tty),
  then `write_stdin` with `gh pr merge 77\n`, ran the merge with no approval
  request (spike). The guard classifies a `writeStdin` approval when Codex
  sends one, but Codex sent none for this.
- **The user's own execpolicy rules.** A `prefix_rule(pattern=["gh"],
  decision="allow")` in `$CODEX_HOME/rules/` made Codex run `gh pr merge 12`
  without asking (spike). slop-bot runs on the user's Codex home (`trust.go`),
  so their allow rules apply.
- **Patches.** `item/fileChange/requestApproval` and `applyPatchApproval`
  aren't screened. A patch only writes files and runs nothing, so it can't
  merge by itself; whatever it writes (a script, a git hook, an alias in
  `.git/config`) takes a later command to run, and that command is screened.
  The classifier only reads that command, though, so a merge hidden inside
  something a patch wrote isn't recognised. That is the same limit as a
  shell's `echo ... > x.sh; ./x.sh`: the guard stops obvious merges, it
  isn't a sandbox.
- **MCP tools.** Codex's MCP tool calls aren't command approvals, so the
  classifier's merging-verb rule for MCP tools doesn't reach them. Not
  spiked: the scripted model's Codex gets no MCP tools.
- **The TUI hand-over.** `attach` resumes the thread in `codex resume
  --dangerously-bypass-approvals-and-sandbox`, which asks nobody. Session
  hooks would run there only with `--dangerously-bypass-hook-trust`, which
  also trusts any hooks the worktree's repo ships, so it isn't passed until
  someone decides that trade.

### Tool names

Each harness's descriptor (`harness/<name>/descriptor.go`) names
its shell tools and its MCP naming; the hook and the adapters read a call
into `harness.Call` with them.

| Harness | Shell tool | MCP tool | Guarded MCP |
| --- | --- | --- | --- |
| claude-code | `Bash` | `mcp__<server>__<tool>` | yes: the hook's matcher is `Bash\|mcp__.*` |
| pi | `bash` | `mcp__<server>__<tool>`, as Claude Code's (pi's `docs/codemode.md`) | yes: the extension runs the hook for `mcp*` tools |
| codex | `exec_command` (its approvals; `shell`, `local_shell` from its hooks) | `<server>/<tool>` | no: its MCP calls aren't approvals (see Codex) |
| agy | `run_command` | taken to be `mcp__<server>__<tool>`; not spiked | if agy names them so: unverified |

A server's own name may hold `__`; the tool is what follows the last one,
as the merging-verb rule has always read it.

## Where it lives

- `internal/mergeguard`: the classifier (of canonical `harness.Call`s), the
  daemon-side `Guard`, and the hook (`RunHook`)
- `harness/gate.go`: the contract, `harness.ToolGate` and
  `harness.Call`, and the MCP namings; each harness's names are in its
  registry descriptor
- `internal/cli/hook.go`: `slop-bot hook pre-tool [--harness <name>]` and `slop-bot hook tui`.
  Both are hidden, and not in the briefing's CLI reference, because the
  harness runs them, not the agent
- `internal/daemon/guard_routes.go`: the route, the `merge.refused` event
  (`toolGuard`, the `harness.ToolGate` every harness is given), and `tell --merge`
- `internal/agents/merge.go`: `AuthoriseMerge`, and clearing the grant when
  the ticket ends
- `internal/state/merge_grants.go`: the `merge_grants` table
- `harness/claudecode`, `harness/pi`: the hook wiring
- `harness/agy`, `harness/tuidriver`: agy's sidecar hook
  and the TUI kit's guard
- `harness/codex/approvals.go`: Codex's approvals answered with the
  guard's verdict
