import { useLayoutEffect, useState, type ComponentType } from "react";
import { Link, useRouter } from "@slop-factory/router";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { History, Plus } from "lucide-react";
import type { Chat, GetChatOptionsResponse } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { chatOptions, chats, chatSource, formText, timeoutMs } from "./chat_api";
import type { ChatMemory, Draft } from "./chat_draft";
import { ChatHistory, ChatScope } from "./chat_history";
import { Composer, type ComposerTools } from "./composer";
import { NewChat } from "./new_chat";
import { useRoute } from "./routes";
import { TranscriptPanel } from "./transcript";
import { TranscriptReader, type Reading } from "./transcript_reader";
import { TicketLink } from "./work";
import "./chat.scss";

type Options = GetChatOptionsResponse;
interface WorkspaceProps {
  memory: ChatMemory;
  tickets: Ticket[];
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

export function ChatContext({ chat, options }: { chat: Chat; options?: Options }) {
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
      {chat.scope?.kind === "ticket" && <TicketLink id={chat.scope.target}> Details</TicketLink>}
    </div>
  );
}

function readOnly(chat: Chat, options?: Options) {
  const available = options?.harnesses.some(h => h.available && h.name === chat.settings?.harness);
  return !chat.live && (chat.archived || chat.workspaceUnavailable || !available);
}

function Session({ draft, options, tools }: { draft: Draft; options?: Options; tools?: WorkspaceProps["tools"] }) {
  const [reader] = useState(() => new TranscriptReader(chatSource(draft.id), draft.bookmark));
  const [reading, setReading] = useState<Reading>({ status: "Loading", revision: 0, paused: draft.bookmark.paused });
  useLayoutEffect(() => reader.watch(setReading), [reader]);
  const { tail, status } = reading;
  const chat = tail?.chat;
  return (
    <>
      {chat && <ChatContext chat={chat} options={options} />}
      <TranscriptPanel reading={reading} reader={reader} bookmark={draft.bookmark} />
      {chat && (readOnly(chat, options) ? (
        <p className="chat-notice">{chat.archived ? "Archived. Unarchive in conversation details to resume." : "Read only. Workspace or harness unavailable."}</p>
      ) : (
        <Composer chat={chat} connected={status === "Live"} draft={draft} refresh={reader.connect}
          continuation={!chat.live && !chat.nativeResume && !!tail.cursor.position} queueLimit={options?.queueLimit ?? 0}
          tools={tools} reply={tail.entries.findLast(entry => entry.kind === "assistant")?.text} />
      ))}
    </>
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

export function ChatWorkspace({ tickets, memory, tools }: WorkspaceProps) {
  const { scope: { panel, chat } } = useRoute();
  const options = useQuery(chatOptions);
  function content() {
    if (panel === "history") return <ChatHistory selected={chat} />;
    if (panel === "new") return options.data && <NewChat tickets={tickets} options={options.data} />;
    if (!chat) return <Home tickets={tickets} options={options.data} />;
    if (!/^[1-9]\d{0,18}$/.test(chat) || BigInt(chat) > 9223372036854775807n) return <p role="alert">Invalid conversation ID.</p>;
    return <Session key={chat} options={options.data} draft={memory.forChat(BigInt(chat))} tools={tools} />;
  }
  return (
    <div className="chat">
      <div className="chat-actions">
        {panel && <Link to="/" search={{ view: "chat", chat }}>Back to chat</Link>}
        {panel !== "history" && <Link to="/" search={{ view: "chat", chat, panel: "history" }}><History size={17} aria-hidden />Chat history</Link>}
        {panel !== "new" && <Link to="/" search={{ view: "chat", chat, panel: "new" }}><Plus size={17} aria-hidden />New chat</Link>}
      </div>
      {options.isError && <div role="alert">Chat options unavailable. <Button onClick={() => void options.refetch()}>Retry</Button></div>}
      {options.isPending && <output>Loading chat options…</output>}
      {content()}
    </div>
  );
}
