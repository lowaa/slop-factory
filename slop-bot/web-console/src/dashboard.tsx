import { WatchList } from "./watch";
import { Attention } from "./attention";
import { attentionCount, unreadCount } from "./attention_items";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { historyPage } from "./queries";
import { useRoute } from "./routes";
import { Agents, Debts, Questions, TicketLink, Tickets, When } from "./work";
import { TicketForm } from "./ticket_form";
import "./dashboard.scss";

function Queue({ data }: { data: Snapshot }) {
  const { scope } = useRoute();
  const navigate = useNavigate();
  const repos = new Set([...data.repositories.map(r => r.name), ...data.queue.flatMap(t => t.repos)]);
  const states = new Set(data.queue.map(t => t.status));
  if (scope.repo) repos.add(scope.repo);
  if (scope.status) states.add(scope.status);
  const matches = data.queue.filter(t => (!scope.repo || t.repos.includes(scope.repo))
    && (!scope.status || scope.status === t.status));
  const filter = (key: "repo" | "status", value: string) => {
    void navigate({ to: "/", search: { ...scope, [key]: value || undefined } });
  };
  return (
    <section>
      <h2>Queue · {matches.length} of {data.queue.length}</h2>
      <div className="filters">
        <label>Repository
          <select value={scope.repo ?? ""} onChange={e => filter("repo", e.target.value)}>
            <option value="">All repositories</option>
            {[...repos].toSorted().map(repo => <option key={repo}>{repo}</option>)}
          </select>
        </label>
        <label>State
          <select value={scope.status ?? ""} onChange={e => filter("status", e.target.value)}>
            <option value="">All states</option>
            {[...states].toSorted().map(s => <option key={s} value={s}>{s.replaceAll("_", " ")}</option>)}
          </select>
        </label>
      </div>
      {matches.length ? <Tickets items={matches} /> : <p>No tickets in this selection.</p>}
    </section>
  );
}

function History() {
  const [tokens, setTokens] = useState([""]);
  const page = useQuery(historyPage(tokens.at(-1)!));
  const next = page.data?.nextPageToken;
  return (
    <section>
      <h2>Done and cancelled · oldest first</h2>
      <div className="filters">
        <Button disabled={tokens.length === 1} onClick={() => setTokens(tokens.slice(0, -1))}>Previous</Button>
        <span>Page {tokens.length}</span>
        <Button disabled={!next} onClick={() => next && setTokens([...tokens, next])}>Next</Button>
      </div>
      {page.isPending && <output>Loading history…</output>}
      {page.isError && <p role="alert">History unavailable or stale. <Button onClick={() => void page.refetch()}>Retry</Button></p>}
      {page.data && (page.data.tickets.length ? <Tickets items={page.data.tickets} /> : <p>No past tickets.</p>)}
    </section>
  );
}

function Capacity({ data }: { data: Snapshot }) {
  return (
    <section>
      <h2>Capacity and usage</h2>
      <p>{data.pools.map(p => p.name + " " + p.active + "/" + p.max).join(" · ")} · Live limit {data.maxLive || "off"}</p>
      <small>Autonomy {data.autonomy ? "on" : "off"} · {data.outstanding} outstanding · Budget {data.budget}</small>
      {data.harnesses.map(h => (
        <small key={h.name}>{h.name} {h.model}{h.isDefault && " · default"}{!h.loaded && " · unavailable"}</small>
      ))}
      {!data.limits.length && <p>No usage reported.</p>}
      {data.limits.map(l => (
        <div className="usage" key={l.harness + "/" + l.window}>
          <strong>{l.harness} · {l.window}</strong> {l.usedPercent}% used · {l.threshold}% threshold
          <progress aria-label={l.harness + " " + l.window} value={l.usedPercent} max={100} />
          {l.held && <strong className="hold">Plan hold</strong>}
          {l.backgroundHeld && <strong className="hold">Background hold</strong>}
          {l.reportedAt && <small>Reported <When at={l.reportedAt} /></small>}
          {l.resetsAt && <small>Resets <When at={l.resetsAt} /></small>}
          {l.lapsesAt && <small>Lapses <When at={l.lapsesAt} /></small>}
        </div>
      ))}
    </section>
  );
}

function Audits({ data }: { data: Snapshot }) {
  return (
    <section>
      <h2>Audits</h2>
      {!data.audits.length && <p>No audits configured.</p>}
      <ul className="rows">
        {data.audits.map(a => (
          <li key={a.repo + "/" + a.name}>
            <strong>{a.repo} · {a.name}</strong> {a.failed && <strong className="hold">Failed</strong>}
            {a.openTicket && <TicketLink id={a.openTicket} />}
            <small>{a.mergedPrs}/{a.mergedPrThreshold || "–"} merged PRs · {a.changedLines}/{a.changedLineThreshold || "–"} changed lines</small>
            {a.lastFiredAt && <small>Last run <When at={a.lastFiredAt} /></small>}
            {a.nextAllowedAt && <small>Next allowed <When at={a.nextAllowedAt} /></small>}
          </li>
        ))}
      </ul>
    </section>
  );
}

function Preview({ data }: { data: Snapshot }) {
  const unread = unreadCount(data);
  // A stalled agent's notices are part of its item, not messages to read.
  const shown = new Set(data.attention?.unread.flatMap(i => i.messageIds));
  return (
    <section>
      <h2>Needs attention · {attentionCount(data)}</h2>
      {!attentionCount(data) && <p>You’re all caught up</p>}
      <Link to="/" search={{ view: "attention" }}>Review decisions and message agents</Link>
      <Questions items={data.questions} agents={data.agents} />
      {!!unread && <h2>Unread messages · {unread}</h2>}
      {data.unread.filter(m => shown.has(m.id)).map(m => (
        <div key={m.id}>
          <strong>{m.sender} · {m.kind}</strong>
          <p>{m.body}</p>
          <small><When at={m.createdAt} /></small>
        </div>
      ))}
    </section>
  );
}

const group = (state: string) =>
  ["starting", "refining", "working", "attached"].includes(state) ? "Active" : "Waiting";

function Workers({ data }: { data: Snapshot }) {
  return (
    <section>
      {!data.agents.length && <p>No active or waiting agents.</p>}
      {["Active", "Waiting"].map(name => {
        const agents = data.agents.filter(a => group(a.state) === name);
        return (
          <div key={name}>
            <h2>{name} agents · {agents.length}</h2>
            <Agents items={agents} tickets={data.queue} />
          </div>
        );
      })}
    </section>
  );
}

function Debt({ data }: { data: Snapshot }) {
  return (
    <section>
      <h2>Open debt · {data.debt.length}</h2>
      <small>{data.repositories.map(r => r.name + " " + (r.debtEnabled ? r.openDebt : "disabled")).join(" · ")}</small>
      {data.debt.length ? <Debts items={data.debt} /> : <p>No open debt.</p>}
    </section>
  );
}

function Overview({ data }: { data: Snapshot }) {
  return (
    <>
      <div className="summary">
        {[
          ["work", "In queue", data.queue.length], ["agents", "Agents", data.agents.length],
          ["attention", "Attention", attentionCount(data)], ["debt", "Open debt", data.debt.length],
        ].map(([view, label, count]) => (
          <Link key={view} to="/" search={{ view }}><strong>{count}</strong>{label}</Link>
        ))}
      </div>
      <div className="panels">
        <Workers data={data} />
        <Capacity data={data} />
        <Preview data={data} />
        <section>
          <h2>Queue · {data.queue.length}</h2>
          {data.queue.length ? <Tickets items={data.queue.slice(0, 6)} /> : <p>No tickets in the queue.</p>}
          <Link to="/" search={{ view: "work" }}>Browse queue by state and repository</Link>
        </section>
        <section>
          <h2>Recently completed · {data.recentCompletions.length}</h2>
          {data.recentCompletions.length ? <Tickets items={data.recentCompletions} /> : <p>No recent completions.</p>}
          <Link to="/" search={{ view: "history" }}>Browse history</Link>
        </section>
        <Audits data={data} />
        <Debt data={data} />
      </div>
    </>
  );
}

const views = { watch: WatchList, dashboard: Overview, work: Queue, agents: Workers, debt: Debt, history: History, attention: Attention };

export function Dashboard({ data }: { data: Snapshot }) {
  const { section } = useRoute();
  if (section.id === "settings" || section.id === "chat" || section.id === "voice") return null;
  const View = views[section.id];
  return (
    <div className="work">
      <small>Workspace · {data.repositories.length} {data.repositories.length === 1 ? "repository" : "repositories"} · Updated <When at={data.asOf} /></small>
      {(section.id === "dashboard" || section.id === "work") && <TicketForm data={data} />}
      <View data={data} />
    </div>
  );
}
