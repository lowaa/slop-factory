import { WatchLink } from "./watch_link";
import { useEffect, useState, type ReactNode } from "react";
import { Link } from "@slop-factory/router";
import { ChevronRight } from "lucide-react";
import type { Agent, Debt, Question, Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { useRoute } from "./routes";
import "./work.scss";

export function When({ at }: { at: string }) {
  if (!at) return null;
  return <time dateTime={at}>{new Date(at).toLocaleString()}</time>;
}

export function TicketLink({ id, children, item, part }: { id: string; part?: string; item?: string; children?: ReactNode }) {
  const { scope, ticket } = useRoute();
  return (
    <Link to="/" search={{ ...scope, part, ticket: id, item: item ?? scope.item }} replace={!!ticket}
      data-ticket={id} aria-current={ticket === id ? "true" : undefined}>
      <span>#{id}</span>{children}
    </Link>
  );
}

export function Tickets({ items }: { items: Ticket[] }) {
  return (
    <ul className="rows tickets">
      {items.map(item => (
        <li key={item.id}>
          <TicketLink id={item.id}>
            <div>
              <strong>{item.title}</strong>{" "}
              <small>{[item.status.replaceAll("_", " "), ...item.repos,
                item.urgent && "urgent", item.background && "background",
                item.needs.length > 0 && "needs " + item.needs.join(", "), item.unmetNeeds && "not on this host",
                item.workedOn && "worked on " + item.workedOn,
                item.blockedBy.length > 0 && "blocked by " + item.blockedBy.map(b => "#" + b.id).join(", "),
              ].filter(Boolean).join(" · ")}</small>
            </div>
            <ChevronRight aria-hidden size={17} />
          </TicketLink>
        </li>
      ))}
    </ul>
  );
}

function Elapsed({ agent }: { agent: Agent }) {
  // Measure from the server's elapsed time, independent of device clock skew.
  const [extra, setExtra] = useState(0);
  useEffect(() => {
    const start = Date.now();
    const timer = setInterval(() => setExtra(Math.floor((Date.now() - start) / 1000)), 1000);
    return () => clearInterval(timer);
  }, []);
  const seconds = Number(agent.elapsedSeconds) + extra;
  return <span>{seconds >= 3600 && Math.floor(seconds / 3600) + "h "}{Math.floor(seconds / 60) % 60}m {seconds % 60}s</span>;
}

// How far a drain has got with an agent, where its state doesn't say.
const drains: Record<string, string> = {
  paused: "paused by the drain", in_turn: "finishing its turn", starting: "starting",
  person_in_session: "a person is in its session", ending: "ending", pausing: "pausing",
};

export function Agents({ items, tickets }: { items: Agent[]; tickets: Ticket[] }) {
  const names = new Map(tickets.map(t => [t.id, t.title]));
  return (
    <ul className="rows">
      {items.map(agent => (
        <li key={agent.id}>
          <TicketLink id={agent.ticket}> {names.get(agent.ticket)}</TicketLink>
          <small><WatchLink agent={agent.id} /> · {agent.spec?.harness} {agent.spec?.model} · {agent.pool}</small>
          <strong>{agent.state.replaceAll("_", " ")}</strong> · <Elapsed key={agent.since + "/" + agent.elapsedSeconds} agent={agent} />
          {agent.drain in drains ? " · " + drains[agent.drain] : agent.parkedAt && " · parked"}
          {agent.note && <p>{agent.note}</p>}
          {agent.lastEventAt && <small>Last event {agent.lastTool} <When at={agent.lastEventAt} /></small>}
        </li>
      ))}
    </ul>
  );
}

export function Questions({ items, agents }: { items: Question[]; agents: Agent[] }) {
  return (
    <ul className="rows">
      {items.map(q => {
        const agent = agents.find(a => a.id === q.agent);
        return (
          <li key={q.id}>
            {agent && <TicketLink id={agent.ticket} />} {q.permission ? "Permission" : "Question"} · {q.agent}
            <p>{q.question}</p>
            <Link to="/" search={{ view: "attention", item: "ask-" + q.id }}>Review {q.permission ? "permission" : "question"} #{q.id}</Link>
            {q.options.join(" / ")} {q.recommend && <small>Recommended · {q.recommend}</small>}
            <small><When at={q.createdAt} /></small>
          </li>
        );
      })}
    </ul>
  );
}

export function Debts({ items }: { items: Debt[] }) {
  return (
    <ul className="rows">
      {items.map(d => (
        <li key={d.id}>
          <strong>{d.repo} · #{d.id}</strong> {d.kind} {d.open ? "" : "Closed"}
          <small>{d.path}{d.line > 0n && " line " + d.line}</small>
          <p>{d.body}</p>
          {d.paydown && <>Paydown <TicketLink id={d.paydown} /></>}
          {d.closeReason}
        </li>
      ))}
    </ul>
  );
}
