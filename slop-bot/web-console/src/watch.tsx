import { useMemo, useState } from "react";
import { Link } from "@slop-factory/router";
import { ArrowLeft, ChevronRight } from "lucide-react";
import type { GetDashboardResponse } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { client } from "./queries";
import { Transcript } from "./transcript";
import { pageSize, type TranscriptSource } from "./transcript_reader";
import { WatchLink } from "./watch_link";
import { WorkerMessage } from "./attention";
import { CommandFeedback } from "./commands";
import Button from "@slop-factory/ui/button";
import { WorkerControl } from "./worker_control";
import "./watch.scss";

function workerSource(agent: string): TranscriptSource {
  return {
    async page(signal, before) {
      const page = await client.getTranscript({ agent, before, pageSize }, { signal, timeoutMs: 10000 });
      if (page.cursor?.agent !== agent) throw new Error("Missing worker cursor");
      return { ...page, cursor: page.cursor };
    },
    async *follow(signal, after) {
      for await (const batch of client.followTranscript({ after }, { signal })) {
        if (batch.cursor?.agent !== agent) throw new Error("Missing worker cursor");
        yield { ...batch, cursor: batch.cursor };
      }
    },
  };
}

export function WatchList({ data }: { data: GetDashboardResponse }) {
  return (
    <section>
      <h2>Active workers</h2>
      {!data.agents.length && <p>No active workers.</p>}
      <ul className="rows tickets">
        {data.agents.map(({ id, ticket, state }) => (
          <li key={id}>
            <WatchLink agent={id}>
              <span>#{ticket} · {state.replaceAll("_", " ")}</span>{id}<ChevronRight aria-hidden size={18} />
            </WatchLink>
          </li>
        ))}
      </ul>
    </section>
  );
}

export function Watch({ agent, active, generation }: { agent: string; active: boolean; generation?: string }) {
  const [message, showMessage] = useState(false);
  const source = useMemo(() => workerSource(agent), [agent]);
  return (
    <div className="watch">
      <div className="worker-bar">
        <Link to="/" replace search={{ view: "watch" }}><ArrowLeft size={18} aria-hidden />Workers</Link>
        <h2>{agent}</h2>
        {active && <Button aria-expanded={message} onClick={() => showMessage(!message)}>Message</Button>}
      </div>
      {active && message && <div className="attention worker-message">
        <CommandFeedback />
        <WorkerMessage agent={agent} />
      </div>}
      <WorkerControl agent={agent} />
      <Transcript key={generation} id={agent} source={source} />
    </div>
  );
}
