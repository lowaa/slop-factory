import { useContext, useLayoutEffect, useState, type ComponentType } from "react";
import { Gallery } from "./gallery";
import { Link, useRouter } from "@slop-factory/router";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { History, Plus } from "lucide-react";
import type { Chat, GetChatOptionsResponse } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { GetDashboardResponse, Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { chatOptions, chats, chatSource, formText, timeoutMs } from "./chat_api";
import type { ChatMemory, Draft } from "./chat_draft";
import { ChatHistory, ChatScope } from "./chat_history";
import { Composer, type ComposerTools } from "./composer";
import { NewChat } from "./new_chat";
import { currentDecision, discussionContext, type Decision } from "./decision_context";
import { Evidence, ReturnToAttention, ReviewAnswer, Unavailable } from "./decision";
import { attentionCount } from "./attention_items";
import { decisionText, statusText } from "./speech/readout";
import { Connected } from "./queries";
import { useRoute, validId } from "./routes";
import { TranscriptPanel } from "./transcript";
import { TranscriptReader, type Reading } from "./transcript_reader";
import { TicketLink } from "./work";
import "./chat.scss";

type Options = GetChatOptionsResponse;
interface WorkspaceProps {
  memory: ChatMemory;
  data: GetDashboardResponse;
  tools?: ComponentType<ComposerTools>;
}

function Context({ chat, options }: { chat: Chat; options?: Options }) {
  const settings = chat.settings!;
  const harness = options?.harnesses.find(h => h.name === settings.harness);
  const directory = settings.repository || (chat.scope?.kind === "repository" ? chat.scope.target : "Workspace root");
  return (
    <>
      <p>{chat.workspaceUnavailable ? "Workspace unavailable" : directory}{settings.ticketWorktree && " · Ticket worktree"}
        {" · "}{settings.model || harness?.defaultModel || "Default model"} · {settings.effort || "Default effort"}</p>
      <p>Full developer access in both modes. Management is guidance only.
        {harness?.turnScopedSteer ? " Steering is best effort during a turn." : " Steering unavailable."}
        {" "}Stopping also cancels queued prompts.</p>
    </>
  );
}

export function ChatContext({ chat, options, draft }: { draft?: Draft; chat: Chat; options?: Options }) {
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const settings = chat.settings!;
  async function update(change: { title?: string; pinned?: boolean; archived?: boolean }) {
    setSaving(true);
    setError("");
    try {
      await chats.updateChat({ id: chat.id, ...change }, { timeoutMs });
    } catch {
      setError("Couldn’t confirm the change. Check the title and turn status, then try again.");
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="chat-context">
      <details>
        <summary>
          <strong>{chat.title}</strong>{chat.pinned && " · Pinned"}{chat.archived && " · Archived"}
          <small><ChatScope chat={chat} /> · {settings.mode} · {settings.harness}</small>
        </summary>
        <div>
          <Context chat={chat} options={options} />
          <form onSubmit={event => {
            event.preventDefault();
            void update({ title: formText(new FormData(event.currentTarget), "title") });
          }}>
            <input aria-label="Conversation title" key={chat.title} defaultValue={chat.title} name="title" required maxLength={512} />
            <Button disabled={saving} type="submit">Rename</Button>
            <Button disabled={saving} onClick={() => void update({ pinned: !chat.pinned })}>{chat.pinned ? "Unpin" : "Pin"}</Button>
            <Button disabled={saving || chat.live} onClick={() => void update({ archived: !chat.archived })}>
              {chat.archived ? "Unarchive" : "Archive"}
            </Button>
          </form>
          {error && <p role="alert">{error}</p>}
        </div>
      </details>
      <Gallery chat={chat} draft={readOnly(chat, options) ? undefined : draft} />
      {chat.scope?.kind === "ticket" && <TicketLink id={chat.scope.target}> Details</TicketLink>}
    </div>
  );
}

function readOnly(chat: Chat, options?: Options) {
  const available = options?.harnesses.some(h => h.available && h.name === chat.settings?.harness);
  return !chat.live && (chat.archived || chat.workspaceUnavailable || !available);
}

interface SessionProps {
  data: GetDashboardResponse;
  draft: Draft;
  options?: Options;
  tools?: WorkspaceProps["tools"];
  decision?: Decision;
}

function Session({ data, draft, options, tools, decision }: SessionProps) {
  const { scope: { ask, subject, panel } } = useRoute();
  const [reader] = useState(() => new TranscriptReader(chatSource(draft.id), draft.bookmark));
  const [reading, setReading] = useState<Reading>({ status: "Loading", revision: 0, paused: draft.bookmark.paused });
  useLayoutEffect(() => reader.watch(setReading), [reader]);
  const { tail } = reading;
  const chat = tail?.chat;
  const available = !ask || !!decision;
  if (ask && chat) {
    if (chat.scope?.kind !== "ticket" || chat.scope.target !== subject) return <p role="alert">Conversation scope does not match this ticket.</p>;
    if (panel === "answer") return <ReviewAnswer ask={ask} subject={subject} />;
  }
  return (
    <>
      {chat && <ChatContext chat={chat} options={options} draft={available ? draft : undefined} />}
      {decision && <Evidence decision={decision} />}
      {!available && <Unavailable ask={ask} />}
      <TranscriptPanel reading={reading} reader={reader} bookmark={draft.bookmark} />
      {chat && available &&
        <SessionComposer data={data} chat={chat} reading={reading} reader={reader} draft={draft} decision={decision} options={options} tools={tools} />}
    </>
  );
}

function voiceContext(data: GetDashboardResponse, chat: Chat, decision?: Decision) {
  return {
    attention: attentionCount(data), status: statusText(chat, data),
    decision: decision && decisionText(decision), ask: decision?.q.id,
  };
}

function SessionComposer({ data, chat, reading, reader, draft, decision, options, tools }: SessionProps & {
  chat: Chat; reading: Reading; reader: TranscriptReader;
}) {
  const connected = useContext(Connected);
  const { menu, ticket } = useRoute();
  const tail = reading.tail!;
  if (readOnly(chat, options)) {
    return <p className="chat-notice">{chat.archived ? "Archived. Unarchive in conversation details to resume." : "Read only. Workspace or harness unavailable."}</p>;
  }
  return (
    <Composer chat={chat} harness={options?.harnesses.find(h => h.name === chat.settings?.harness)}
      context={decision && discussionContext(decision)} connected={reading.status === "Live" && (!decision || connected)}
      draft={draft} refresh={reader.connect} continuation={!chat.live && !chat.nativeResume && !!tail.cursor.position}
      queueLimit={options?.queueLimit ?? 0} tools={tools} reply={tail.entries.findLast(entry => entry.kind === "assistant")}
      voice={connected && !menu && !ticket ? voiceContext(data, chat, decision) : undefined} />
  );
}

function Home({ tickets, options }: { tickets: Ticket[]; options?: Options }) {
  const router = useRouter();
  const home = useQuery({
    queryKey: ["chat-home"], gcTime: 0,
    queryFn: ({ signal }) => chats.listChats({ scope: { kind: "global" }, pageSize: 1 }, { signal, timeoutMs }),
  });
  const chat = home.data?.chats[0];
  useLayoutEffect(() => {
    if (chat) void router.navigate({ to: "/", search: { view: "chat", chat: String(chat.id) }, replace: true });
  }, [chat, router]);
  if (home.isError) return <p role="alert">Couldn’t open global chat. <Button onClick={() => void home.refetch()}>Retry</Button></p>;
  if (home.isPending || chat) return <output>Opening global chat…</output>;
  return options && <NewChat tickets={tickets} options={options} />;
}

function Actions({ data, decision }: { data: GetDashboardResponse; decision?: Decision }) {
  const { scope: { panel, chat, ask, subject } } = useRoute();
  if (ask) return (
    <div className="chat-actions">
      <ReturnToAttention ask={ask} data={data} />
      {chat && !panel && <Link to="/" search={{ view: "chat", chat }}>Open chat</Link>}
      {panel ? <Link to="/" search={{ view: "chat", ask, subject, chat }}>{chat ? "Back to chat" : "Choose conversation"}</Link>
        : chat ? <Link to="/" search={{ view: "chat", ask, subject, chat, panel: "answer" }}>Review answer #{ask}</Link>
          : decision && <Link to="/" search={{ view: "chat", ask, subject, panel: "new" }}>New ticket chat</Link>}
    </div>
  );
  return (
    <div className="chat-actions">
      {!panel && <Link to="/" search={{ view: "attention" }}>Needs attention · {attentionCount(data)}</Link>}
      {panel && <Link to="/" search={{ view: "chat", chat }}>Back to chat</Link>}
      {panel !== "history" && <Link to="/" search={{ view: "chat", chat, panel: "history" }}><History size={17} aria-hidden />Chat history</Link>}
      {panel !== "new" && <Link to="/" search={{ view: "chat", chat, panel: "new" }}><Plus size={17} aria-hidden />New chat</Link>}
    </div>
  );
}

export function ChatWorkspace({ data, memory, tools }: WorkspaceProps) {
  const { scope: { panel, chat, ask, subject } } = useRoute();
  const tickets = data.queue;
  const decision = ask ? currentDecision(data, ask, subject) : undefined;
  const options = useQuery(chatOptions);
  function content() {
    if (ask && !decision && (!chat || panel === "new")) return <Unavailable ask={ask} />;
    if (panel === "history" || (ask && !chat && panel !== "new")) return <ChatHistory selected={chat} ask={ask} subject={subject} />;
    if (panel === "new") return options.data && <NewChat tickets={tickets} options={options.data} ask={ask} subject={subject} />;
    if (!chat) return <Home tickets={tickets} options={options.data} />;
    if (!validId(chat)) return <p role="alert">Invalid conversation ID.</p>;
    return <Session data={data} key={chat + "/" + ask + "/" + data.retentionGeneration} decision={decision} options={options.data} draft={memory.forChat(BigInt(chat), ask, data.retentionGeneration)} tools={tools} />;
  }
  return (
    <div className="chat">
      <Actions data={data} decision={decision} />
      {!chat && decision && <Evidence decision={decision} />}
      {options.isError && <div role="alert">Chat options unavailable. <Button onClick={() => void options.refetch()}>Retry</Button></div>}
      {options.isPending && <output>Loading chat options…</output>}
      {content()}
    </div>
  );
}
