import { appendFileSync, existsSync, readFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { setTimeout } from "node:timers/promises";

// Stands in for pi in its RPC mode, so that a run costs no tokens and a turn's
// length is the voice's own. It answers with what an agent might write.
const replies = [
  "Done. The retry test passed on its second run, and I pushed the fix to the branch.\n\n```go\nfunc retry(n int) error { return nil }\n```\n",
  "I looked at the three failing checks.\n\n- **lint**: a missing import, fixed\n- **unit**: passes now\n- **e2e**: still failing, the login page never loads\n\nDo you want me to keep digging into the login page, or open the pull request as it is?\n",
  "The kitchen quote comes to $4,250 including GST. Labour is most of it.\n\n| Item | Cost |\n| --- | --- |\n| Labour | $2,900 |\n| Materials | $1,350 |\n",
  "Yes, that's right.\n",
  "I renamed the setting and updated the docs. Warning: the old name is no longer read, so anyone who still has it in their config will get an error at start-up. The release notes say so.\n\n```diff\n-retention: 30\n+retention_days: 30\n```\n\nAll 212 tests pass.\n",
  "The branch is two commits behind main. I merged main in, resolved one conflict in the changelog, and ran the tests again. Everything passes. The next step is the review, which I have started.\n",
];

// The models that take as long as an agent does, a quick one or not.
const slow: Record<string, { ms: number; says: (turn: number) => string }> = {
  "acceptance/thinking": { ms: 3000, says: () => "OK, noted." },
  "acceptance/long": { ms: 3000, says: turn => replies[[1, 4, 5][turn % 3]] },
  "acceptance/slow": { ms: 17_000, says: () => "OK, noted." },
};

const args = process.argv.slice(2);
const flag = (name: string) => args[args.indexOf(name) + 1];

function send(event: object) {
  process.stdout.write(JSON.stringify(event) + "\n");
}

function says(text: string, stopReason = "stop") {
  send({ type: "message_end", message: { role: "assistant", stopReason, content: [{ type: "text", text }] } });
}

async function works(stopped: AbortSignal) {
  for (let step = 1; step <= 60; step++) {
    says(`Step ${step} of the migration is finished.`, "toolUse");
    try {
      await setTimeout(2000, undefined, { signal: stopped }); // oxlint-disable-line no-await-in-loop -- one step at a time
    } catch {
      return;
    }
  }
  says("The migration is finished.");
  send({ type: "agent_settled", aborted: false });
}

async function thinks(ms: number, reply: string, stopped: AbortSignal) {
  try {
    await setTimeout(ms, undefined, { signal: stopped });
  } catch {
    return; // whoever stopped it has said so
  }
  says(reply);
  send({ type: "agent_settled", aborted: false });
}

async function serve() {
  // As pi does, it knows a session again: Console asks what to do otherwise.
  const session = ".acceptance-" + flag("--session-id");
  let prompts = existsSync(session) ? readFileSync(session).length : 0;
  let work: AbortController | undefined;
  for await (const line of createInterface({ input: process.stdin })) {
    const { id, type }: { id: string; type: string } = JSON.parse(line);
    const answer = (data: object) => send({ id, type: "response", command: type, success: true, data });
    if (type === "get_state") {
      answer({ sessionId: flag("--session-id"), messageCount: prompts, model: { provider: "p", id: flag("--model") } });
    } else if (type === "get_commands") {
      answer({ commands: [] });
    } else if (type === "abort") {
      work?.abort();
      send({ type: "agent_settled", aborted: true });
    } else if (type === "prompt") {
      appendFileSync(session, ".");
      prompts++;
      answer({ disposition: "started" });
      send({ type: "agent_start" });
      if (flag("--model") === "acceptance/work") {
        work = new AbortController();
        void works(work.signal);
        continue;
      }
      const thought = slow[flag("--model")];
      if (thought) {
        work = new AbortController();
        void thinks(thought.ms, thought.says(prompts), work.signal);
        continue;
      }
      says(flag("--model") === "acceptance/brief" ? "OK." : replies[prompts % replies.length]);
      send({ type: "agent_settled", aborted: false });
    }
  }
}

if (args[0] === "--version") console.log("1.11.0");
else if (args[0] === "auth") console.log('{"status":"ready","provider":"p","authType":"oauth"}');
else await serve();
