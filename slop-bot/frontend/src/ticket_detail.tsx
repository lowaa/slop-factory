import { useLayoutEffect, useRef } from "react";
import { useRoute } from "./routes";
import { Gallery } from "./gallery";
import { WatchLink } from "./watch_link";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import type { GetDashboardResponse, GetTicketResponse, Ticket, TicketRef } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { ticketDetail } from "./queries";
import { SharedAs } from "./sharing";
import { TicketActions } from "./ticket_form";
import { Agents, Debts, Questions, TicketLink, When } from "./work";

function Dependencies({ title, items }: { title: string; items: TicketRef[] }) {
  if (!items.length) return null;
  return (
    <section>
      <h4>{title}</h4>
      {items.map(t => (
        <div key={t.id}><TicketLink id={t.id}> {t.title}</TicketLink> · {t.status.replaceAll("_", " ")}</div>
      ))}
    </section>
  );
}

function SectionHeading({ part, title }: { part: string; title: string }) {
  const route = useRoute();
  const heading = useRef<HTMLHeadingElement>(null);
  useLayoutEffect(() => {
    if (route.part === part) {
      heading.current?.focus();
      heading.current?.scrollIntoView?.({ block: "start" });
    }
  }, [part, route.part]);
  return <h4 ref={heading} tabIndex={-1}>{title}</h4>;
}

function Reviews({ ticket }: { ticket: Ticket }) {
  return (
    <section>
      <SectionHeading part="review" title={"Pull requests · " + ticket.reviews.length} />
      {ticket.reviews.map(r => {
        const label = r.repo + " #" + r.number;
        return (
          <div key={label}>
            {r.url.startsWith("https://") ? <a href={r.url} rel="noreferrer">{label}</a> : label} · {r.state}
            <small>{r.branch} <When at={r.checkedAt} /></small>
          </div>
        );
      })}
    </section>
  );
}

function Progress({ data, ticket }: { data: GetTicketResponse; ticket: Ticket }) {
  return (
    <section>
      <SectionHeading part="status" title="Progress" />
      <Agents items={data.agents} tickets={[ticket]} />
      <Questions items={data.questions} agents={data.agents} />
      {!data.runs.length && !data.agents.length && <p>No runs yet.</p>}
      {data.runs.map(run => (
        <div key={run.agent}>
          <WatchLink agent={run.agent} /> · {run.state.replaceAll("_", " ")}
          <small>{run.spec?.harness} {run.spec?.model} {run.spec?.effort} {run.movedTo && " → " + run.movedTo}</small>
          <small><When at={run.started} />{run.ended && <> – <When at={run.ended} /></>}</small>
          {run.worktrees.map(w => (
            <div key={w.repo}>Worktree · {w.repo}{w.primary && " (primary)"} <code>{w.branch}</code></div>
          ))}
        </div>
      ))}
    </section>
  );
}

function Summary({ t }: { t: Ticket }) {
  return (
    <>
      <h3>{t.title}</h3>
      <strong>{t.status.replaceAll("_", " ")}</strong> · {t.repos.join(", ")} · {t.assignee || "Unassigned"}
      <small>{t.spec?.harness} {t.spec?.model} {t.spec?.effort} {t.invalidSpec && "Invalid configuration"}</small>
      <small>{t.autoMerge && "Auto-merge · "}{t.background && "Background · "}{t.urgent && "Urgent " + t.urgentReason}</small>
      {t.needs.length > 0 && <small>Needs {t.needs.join(", ")}</small>}
      {t.workedOn && <p>Worked on {t.workedOn}. Its agent is there, not on this host.</p>}
      {t.putOff && <p>Put off{t.putOffReason && ": " + t.putOffReason}</p>}
      {t.unmetNeeds && <p>Won’t start here: {t.unmetNeeds}.</p>}
      <SharedAs share={t.share} />
      {t.parent && <>Parent <TicketLink id={t.parent} /></>}
    </>
  );
}

export function TicketDetail({ id, snapshot }: { id: string; snapshot?: GetDashboardResponse }) {
  const query = useQuery(ticketDetail(id));
  if (query.isPending) return <output>Loading ticket…</output>;
  if (query.error instanceof ConnectError && query.error.code === Code.NotFound) {
    return <output>This ticket is unavailable.</output>;
  }
  const { data } = query;
  const t = data?.ticket;
  return (
    <div className="work">
      {query.isError && <p role="alert">Ticket unavailable or stale. <Button onClick={() => void query.refetch()}>Retry</Button></p>}
      {data && t && (
        <>
          <small>Checked <When at={new Date(query.dataUpdatedAt).toISOString()} /></small>
          <Summary t={t} />
          <Gallery ticket={t.id} />
          <p>{data.body}</p>
          {snapshot && !query.isError && <TicketActions data={snapshot} detail={data} ticket={t} />}
          <Dependencies title="Blocked by" items={t.blockedBy} />
          <Dependencies title="Resolved dependencies" items={data.allBlockers.filter(b => !t.blockedBy.some(open => open.id === b.id))} />
          <Dependencies title="Blocks" items={data.blocks} />
          <Progress data={data} ticket={t} />
          <Reviews ticket={t} />
          {data.debt.length > 0 && <section><h4>Linked debt</h4><Debts items={data.debt} /></section>}
          <section>
            <h4>Comments · {data.comments.length}</h4>
            {data.comments.map(c => (
              <div key={c.id}>
                <strong>{c.author}</strong> <When at={c.createdAt} />
                <p>{c.body}</p>
              </div>
            ))}
          </section>
        </>
      )}
    </div>
  );
}
