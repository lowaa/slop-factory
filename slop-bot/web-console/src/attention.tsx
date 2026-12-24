import { useState, type ReactNode } from "react";
import { useNavigate } from "@slop-factory/router";
import { useRoute, validId } from "./routes";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { type Agent, type AttentionItem, type GetDashboardResponse as Snapshot, type MessageLink, type Question, type Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { client, management, ticketDetail } from "./queries";
import { CommandFeedback } from "./commands";
import { Command } from "./command_form";
import { DependentsChoice, Waiting } from "./dependents";
import { decision, undecided } from "./dependents_decision";
import { useAction } from "./use_action";
import { TicketLink, When } from "./work";
import { attentionCount, unreadCount } from "./attention_items";
import { ConversationSpeech } from "./speech/conversation";
import { decisionText } from "./speech/readout";
import "./attention.scss";

function Target({ ticket, agent, item }: { ticket?: Ticket; agent?: string; item: string }) {
  return (
    <>
      {ticket && <TicketLink id={ticket.id} item={item}>{ticket.title}</TicketLink>}
      <small>{agent ?? "No live agent"} · {ticket?.repos.join(", ")}</small>
    </>
  );
}

const timeout = { timeoutMs: 15000 };

function Reply({ label, action, send }: {
  label: string;
  action: ReturnType<typeof useAction>;
  send: () => void;
}) {
  return (
    <>
      <label>{label}
        <textarea rows={2} value={action.text} disabled={action.disabled} maxLength={12000}
          onChange={e => action.edit(e.target.value)} />
      </label>
      <Button variant="tonal" disabled={action.disabled || !action.text.trim()} onClick={send}>{label}</Button>
    </>
  );
}

function Permission({ q }: { q: Question }) {
  const action = useAction("permission-" + q.id);
  const { agent, id: askId } = q;
  const detail = useQuery({
    queryKey: ["permission", agent, String(askId)], gcTime: 0,
    queryFn: ({ signal }) => client.getPermission({ agent, askId }, { signal, ...timeout }),
  });
  function decide(allow: boolean) {
    const verb = allow ? "Allowed" : "Denied";
    action.submit(verb + " call #" + askId + " · " + agent,
      requestId => client.decidePermission({ requestId, agent, askId, allow }, timeout));
  }
  if (detail.isPending) return <output>Checking call…</output>;
  if (detail.isError) return <p role="alert">Call unavailable. <Button onClick={() => void detail.refetch()}>Check again</Button></p>;
  return (
    <>
      {detail.data.canAllow ? <pre>{detail.data.call}</pre>
        : <p>Cannot show the complete call safely. Review it in the CLI to allow it.</p>}
      <p>This answers only this tool call. The waiting turn can continue.</p>
      <div className="choices">
        <Button disabled={action.disabled} onClick={() => decide(false)}>Deny</Button>
        {detail.data.canAllow &&
          <Button variant="tonal" disabled={action.disabled} onClick={() => decide(true)}>Allow once</Button>}
      </div>
    </>
  );
}

function Answer({ q, ticket, reviewing }: { q: Question; ticket?: Ticket; reviewing?: boolean }) {
  const action = useAction("ask-" + q.id);
  const [spoken, setSpoken] = useState<string>();
  const { menu, ticket: detail } = useRoute();
  const { id: askId, agent } = q;
  function send(text: string) {
    setSpoken(undefined);
    action.submit("Answer queued for #" + askId + " · " + agent,
      requestId => client.answerQuestion({ requestId, agent, askId, text }, timeout));
  }
  function edit(text: string) {
    if (spoken === undefined) action.edit(text);
    else setSpoken(text || undefined);
  }
  return <>
    <div className="choices">
      {[...new Set(q.options)].map(option => (
        <Button key={option} disabled={action.disabled} onClick={() => edit(option)}>{option}</Button>
      ))}
    </div>
    <p>Only this question will close. The agent receives your answer.</p>
    {spoken === undefined ? <Reply label="Send answer" action={action} send={() => send(action.text)} /> :
      <label>Answer draft
        <textarea rows={2} value={spoken} disabled={action.disabled} maxLength={12000} onChange={e => edit(e.target.value)} />
      </label>}
    {reviewing && ticket && !menu && !detail &&
      <ConversationSpeech kind="answer" decision={decisionText({ q, ticket })}
        target={`Send answer to worker ${agent} for ticket ${ticket.id}, question ${askId}`}
        text={spoken ?? action.text} dictated={spoken !== undefined} busy={action.disabled}
        disabled={action.disabled || !spoken?.trim() || spoken.length > 12000}
        dictate={setSpoken} confirm={() => { if (spoken) send(spoken); }} />}
  </>;
}

export function Ask({ q, ticket, reviewing }: { q: Question; ticket?: Ticket; reviewing?: boolean }) {
  const navigate = useNavigate();
  const key = "ask-" + q.id;
  return (
    <section>
      <h3 tabIndex={-1} id={key}>{q.permission ? "Permission" : "Question"} #{q.id}</h3>
      <Target ticket={ticket} agent={q.agent} item={key} />
      <small><When at={q.createdAt} /></small>
      <p><strong>{q.question}</strong></p>
      {q.recommend && <p>Recommended · {q.recommend}</p>}
      {q.permission ? <Permission q={q} /> : <>
        {ticket && !reviewing && (
          <Button onClick={() => void navigate({ to: "/", search: { view: "chat", ask: String(q.id), subject: ticket.id } })}>
            Discuss with orchestrator
          </Button>
        )}
        <Answer key={q.id} q={q} ticket={ticket} reviewing={reviewing} />
      </>}
    </section>
  );
}

function Discussion({ ticket, agent }: { ticket: Ticket; agent?: Agent }) {
  const { id, version } = ticket;
  const detail = useQuery(ticketDetail(id));
  const key = "discussion-" + id + "-" + version;
  const current = detail.data?.ticket;
  const action = useAction(key);
  return (
    <section>
      <h3>Discussion</h3>
      <Target ticket={ticket} agent={agent?.id} item={key} />
      {detail.isPending ? <output>Loading discussion…</output>
        : detail.isError || current?.version !== version || current.status !== "discussion" ?
          <p role="alert">Discussion unavailable or changed. <Button onClick={() => void detail.refetch()}>Retry</Button></p> : <>
      <p>{current.discussion || "Open the ticket to review the discussion."}</p>
      <p>Your resolution will be posted on the ticket and work can resume.</p>
      <Reply label="Resolve discussion" action={action} send={() => action.submit("Discussion resolved on #" + id,
        requestId => client.resolveDiscussion({ requestId, ticket: id, version, resolution: action.text }, timeout))} />
      </>}
    </section>
  );
}

function Merge({ ticket, agent }: { ticket: Ticket; agent: Agent }) {
  const [confirm, setConfirm] = useState(false);
  const action = useAction("merge-" + agent.id);
  return (
    <section>
      <h3>Merge approval</h3>
      <Target ticket={ticket} agent={agent.id} item={"merge-" + agent.id} />
      {ticket.reviews.map(r => <p key={r.repo + r.number}>{r.repo} #{r.number} · {r.branch} · {r.state}</p>)}
      <p>Authorise merging all work on this ticket until it ends, including by a replacement agent.
        This sends the go-ahead to {agent.id}.</p>
      {confirm ? <div className="choices">
        <Button onClick={() => setConfirm(false)}>Cancel</Button>
        <Button variant="danger" disabled={action.disabled} onClick={() => action.submit("Merge authorised for #" + ticket.id,
          requestId => client.approveMerge({ requestId, ticket: ticket.id, version: ticket.version,
            agent: agent.id, waitingSince: agent.since, waitId: agent.waitId }, timeout))}>Confirm merge approval</Button>
      </div> : <Button disabled={action.disabled} onClick={() => setConfirm(true)}>Approve merge…</Button>}
    </section>
  );
}

export function WorkerMessage({ agent }: { agent: string }) {
  const action = useAction("message-" + agent);
  return (
    <>
      <p>Steer the current turn or queue text for the next one. Questions stay open. No permissions or merge rights change.</p>
      <Reply label="Send message" action={action} send={() => action.submit("Message queued for " + agent,
        requestId => client.sendMessage({ requestId, agent, text: action.text }, timeout))} />
    </>
  );
}

interface ItemProps { item: AttentionItem; data: Snapshot; tickets: Map<string, Ticket> }

function AskItem({ item, data, tickets }: ItemProps) {
  const q = data.questions.find(question => question.id === item.ask);
  return q && <Ask q={q} ticket={tickets.get(data.agents.find(a => a.id === q.agent)?.ticket ?? "")} />;
}

function DiscussionItem({ item, data, tickets }: ItemProps) {
  const ticket = tickets.get(item.ticket);
  return ticket && <Discussion ticket={ticket} agent={data.agents.find(a => a.ticket === ticket.id)} />;
}

function MergeItem({ item, data, tickets }: ItemProps) {
  const ticket = tickets.get(item.ticket);
  const agent = data.agents.find(a => a.id === item.agent);
  return ticket && agent && <Merge key={agent.id + agent.since + agent.waitId + ticket.version} ticket={ticket} agent={agent} />;
}

// A notice told many times is one item: show its latest copy and how often.
function MessageItem({ item, data, tickets }: ItemProps) {
  const m = data.unread.findLast(message => item.messageIds.includes(message.id));
  return m && (
    <section>
      <h3>Message from {m.sender}{item.count > 1n && <> · {String(item.count)} times</>}</h3>
      {m.ticket && <TicketLink id={m.ticket} item={"notice-" + m.id}>{tickets.get(m.ticket)?.title}</TicketLink>}
      <small><When at={m.createdAt} /></small>
      <p>{m.body}</p>
      <MessageLinks links={m.links} />
    </section>
  );
}

// Only slop-bot's own links are followable; an address in the body may be
// anyone's words.
function MessageLinks({ links }: { links: MessageLink[] }) {
  const safe = links.filter(l => l.url.startsWith("https://"));
  return safe.length > 0 && (
    <ul className="message-links">
      {safe.map(l => <li key={l.url + l.label}><a href={l.url} rel="noreferrer noopener" target="_blank">{l.label}</a></li>)}
    </ul>
  );
}

// Its stall notices are its own: show the latest, not each as a message.
function StalledItem({ item, data, tickets }: ItemProps) {
  const notice = data.unread.findLast(message => item.messageIds.includes(message.id));
  return (
    <section>
      <h3>Stalled worker</h3>
      <Target ticket={tickets.get(item.ticket)} agent={item.agent} item={"stalled-" + item.agent} />
      {notice && <small><When at={notice.createdAt} /></small>}
      <p>{notice?.body ?? "It stopped without saying why."} Steer it with a message below.</p>
    </section>
  );
}

function usePutOff({ id, version }: Ticket) {
  const action = useAction("put-off-" + id);
  const set = (on: boolean, outcome: string) => action.submit(outcome,
    () => management.editTicket({ id, version, putOff: { on, reason: on ? action.text.trim() : "" } }, timeout));
  return { ...action, set };
}

function Unassigned({ ticket }: { ticket: Ticket }) {
  const action = usePutOff(ticket);
  return (
    <section>
      <h3>Agent-filed ticket</h3>
      <TicketLink id={ticket.id} item={"unassigned-" + ticket.id}>{ticket.title}</TicketLink>
      <p>No one has taken it. Open it to assign or cancel it, or put it off.</p>
      <label>Reason to put it off (optional)
        <textarea rows={1} value={action.text} disabled={action.disabled} maxLength={500}
          onChange={e => action.edit(e.target.value)} />
      </label>
      <Button disabled={action.disabled} onClick={() => action.set(true, "Put off #" + ticket.id)}>Not now</Button>
    </section>
  );
}

function UnassignedItem({ item, tickets }: ItemProps) {
  const ticket = tickets.get(item.ticket);
  return ticket && <Unassigned ticket={ticket} />;
}

function PutOff({ ticket }: { ticket: Ticket }) {
  const action = usePutOff(ticket);
  return (
    <section>
      <TicketLink id={ticket.id} item={"put_off-" + ticket.id}>{ticket.title}</TicketLink>
      {ticket.putOffReason && <p>{ticket.putOffReason}</p>}
      <Button disabled={action.disabled} aria-label={"Bring back #" + ticket.id}
        onClick={() => action.set(false, "Brought back #" + ticket.id)}>Bring back</Button>
    </section>
  );
}

function PutOffItem({ item, tickets }: ItemProps) {
  const ticket = tickets.get(item.ticket);
  return ticket && <PutOff ticket={ticket} />;
}

// A cancelled ticket still blocks, on purpose or not: only the user can say it
// no longer should. The queue has no ended tickets, so it is read on its own.
function CancelledBlockerItem({ item: { ticket: id, text, dependents } }: ItemProps) {
  const detail = useQuery(ticketDetail(id));
  const version = detail.data?.ticket?.version;
  return (
    <section>
      <h3>Cancelled, but still waited on</h3>
      <TicketLink id={id} item={"cancelled-" + id}>{text}</TicketLink>
      <p>These can’t start until this is settled: <Waiting ids={dependents} /></p>
      {detail.isError && <p role="alert">Ticket unavailable. <Button onClick={() => void detail.refetch()}>Retry</Button></p>}
      {version && <Command label="Settle" name={"settle/" + id} initial={undecided} revision={dependents.join()} submit="Apply"
        run={value => management.editTicket({ id, version, status: "cancelled", dependents: decision(value, dependents) }, timeout)}>
        {(value, set) => <DependentsChoice settling waiting={dependents} value={value} update={set} />}
      </Command>}
    </section>
  );
}

// The page can't fix the machine, and doctor's fixes are commands to run.
function DoctorItem({ item }: ItemProps) {
  return (
    <section>
      <h3>Failing check</h3>
      <p><strong>{item.check}</strong></p>
      <p>{item.text}</p>
      <p>Run <code>slop-bot doctor</code> on the machine to see how to fix it. This clears within minutes of the fix.</p>
    </section>
  );
}

const items: Record<string, (props: ItemProps) => ReactNode> = {
  question: AskItem, permission: AskItem, discussion: DiscussionItem, merge: MergeItem,
  stalled: StalledItem, unassigned: UnassignedItem, cancelled_blocker: CancelledBlockerItem, doctor: DoctorItem, message: MessageItem, put_off: PutOffItem,
};

function Item(props: ItemProps) {
  const Kind = items[props.item.kind];
  return Kind && <Kind {...props} />;
}

function Items({ list, ...props }: Omit<ItemProps, "item"> & { list?: AttentionItem[] }) {
  return list?.map(i => (
    <Item key={[i.kind, i.ask, i.ticket, i.agent, i.messageIds.at(-1), i.check].join("/")} item={i} {...props} />
  ));
}

export function Attention({ data }: { data: Snapshot }) {
  const { scope: { item } } = useRoute();
  const ask = item?.startsWith("ask-") && item.slice(4);
  const tickets = new Map(data.queue.map(t => [t.id, t]));
  const count = attentionCount(data);
  const unread = unreadCount(data);
  const putOff = data.attention?.putOff;
  return (
    <div className="attention">
      <CommandFeedback />
      <h2>Needs attention · {count}</h2>
      {ask && validId(ask) && !data.questions.some(q => String(q.id) === ask) &&
        <p id={item} tabIndex={-1}>Question #{ask} is no longer pending.</p>}
      {!count && <p>You’re all caught up</p>}
      <Items list={data.attention?.items} data={data} tickets={tickets} />
      {!!putOff?.length && <h2>Put off · {putOff.length}</h2>}
      <Items list={putOff} data={data} tickets={tickets} />
      {!!unread && <h2>Unread messages · {unread}</h2>}
      <Items list={data.attention?.unread} data={data} tickets={tickets} />
      {!!data.agents.length && <h2>Message an agent</h2>}
      {data.agents.map(a => (
        <section key={a.id}>
          <Target ticket={tickets.get(a.ticket)} agent={a.id} item={"message-" + a.id} />
          <WorkerMessage agent={a.id} />
        </section>
      ))}
    </div>
  );
}
