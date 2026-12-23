import { useContext } from "react";
import { Link } from "@slop-factory/router";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { currentDecision, type Decision } from "./decision_context";
import { Ask } from "./attention";
import { CommandFeedback } from "./commands";
import { Connected, dashboard } from "./queries";
import { TicketLink } from "./work";
import "./decision.scss";

export function Evidence({ decision: { q, ticket } }: { decision: Decision }) {
  return (
    <details className="evidence">
      <summary>Question #{q.id} · {q.question}</summary>
      <TicketLink id={ticket.id}>{ticket.title}</TicketLink>
      <p>Worker {q.agent} asked</p>
      <p>{q.question}</p>
      {!!q.options.length && <p>Options · {q.options.join(" / ")}</p>}
      {q.recommend && <p>Worker recommendation · {q.recommend}</p>}
      <p>Each message includes this context. Orchestrator suggestions are advisory. Only send your answer after review.</p>
    </details>
  );
}

export function Unavailable({ ask }: { ask: string }) {
  return <output className="chat-notice">Question #{ask} is no longer available for this ticket. Check Attention for remaining items.</output>;
}

export function ReviewAnswer({ ask, subject }: { ask: string; subject?: string }) {
  const connected = useContext(Connected);
  const check = useQuery(dashboard);
  const decision = check.data && currentDecision(check.data, ask, subject);
  function content() {
    if (!connected || check.isError) {
      return <p role="alert">Couldn’t verify this question. <Button onClick={() => void check.refetch()}>Retry</Button></p>;
    }
    if (!check.isFetchedAfterMount) return <output>Refreshing question…</output>;
    if (!decision) return <Unavailable ask={ask} />;
    return <Ask {...decision} reviewing />;
  }
  return (
    <div className="work attention answer-review">
      <CommandFeedback />
      <h2>Your decision</h2>
      {content()}
    </div>
  );
}

export function ReturnToAttention({ ask, data }: { ask: string; data: Snapshot }) {
  const target = data.questions.find(q => String(q.id) === ask) ?? data.questions[0];
  return <Link to="/" search={{ view: "attention", item: target && "ask-" + target.id }}>Back to attention</Link>;
}
