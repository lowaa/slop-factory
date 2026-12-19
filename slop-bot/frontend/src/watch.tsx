import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, ChevronRight } from "lucide-react";
import type { Agent } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { client } from "./connection";
import { Transcript } from "./transcript";
import { pageSize, type TranscriptSource } from "./transcript_reader";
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

export function WatchLink({ agent, children }: { agent: string; children?: ReactNode }) {
  return <Link to="/" search={{ view: "watch", agent }}>{children ?? `Watch ${agent}`}</Link>;
}

function Workers() {
  const [request, refresh] = useState(() => ({}));
  const [agents, setAgents] = useState<Agent[] | null>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void client.getDashboard(request, { signal, timeoutMs: 10000 }).then(
      data => { if (!signal.aborted) setAgents(data.agents); },
      () => { if (!signal.aborted) setAgents(null); },
    );
    return () => controller.abort();
  }, [request]);

  return (
    <>
      <div className="worker-bar">
        <h2>Active workers</h2>
        <Button variant="ghost" onClick={() => refresh({})}>Refresh</Button>
      </div>
      <ul className="tickets">
        {agents?.map(({ id, ticket, state }) => (
          <li key={id}>
            <WatchLink agent={id}><span>#{ticket} · {state}</span>{id}<ChevronRight aria-hidden size={18} /></WatchLink>
          </li>
        ))}
      </ul>
      {!agents?.length && <output className="detail">
        {agents === undefined ? "Loading…" : agents ? "No active workers" : "Workers unavailable. Refresh to retry."}
      </output>}
    </>
  );
}

export function Watch({ agent }: { agent?: string }) {
  const source = useMemo(() => agent && workerSource(agent), [agent]);
  if (!source || !agent) return <Workers />;
  return (
    <div className="watch">
      <div className="worker-bar">
        <Link to="/" replace search={{ view: "watch" }}><ArrowLeft size={18} aria-hidden />Workers</Link>
        <h2>{agent}</h2>
      </div>
      <Transcript id={agent} source={source} />
    </div>
  );
}
