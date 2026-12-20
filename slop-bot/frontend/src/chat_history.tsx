import { useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { Pin } from "lucide-react";
import type { Chat } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { chats, timeoutMs } from "./chat_api";
import { When } from "./work";

export function ChatScope({ chat }: { chat: Chat }) {
  const { kind, target } = chat.scope!;
  if (kind === "global") return <>Global</>;
  return <>{kind === "ticket" ? "Ticket #" : "Repository · "}{target}</>;
}

export function ChatHistory({ selected, ask, subject }: { selected?: string; ask?: string; subject?: string }) {
  const [search, setSearch] = useState("");
  const [archived, setArchived] = useState(false);
  const [pinnedOnly, setPinned] = useState(false);
  const result = useInfiniteQuery({
    queryKey: ["chat-history", search, archived, pinnedOnly, subject],
    initialPageParam: "",
    queryFn: ({ signal, pageParam }) => chats.listChats({
      scope: subject ? { kind: "ticket", target: subject } : undefined, search, archived, pinnedOnly, pageToken: pageParam,
    }, { signal, timeoutMs }),
    getNextPageParam: page => page.nextPageToken || undefined,
    gcTime: 0,
  });
  return (
    <div className="chat-form">
      <h2>{subject ? "Conversations for ticket #" + subject : "Conversation history"}</h2>
      <label>Search titles and messages
        <input type="search" value={search} maxLength={1024} onChange={event => setSearch(event.target.value)} />
      </label>
      <div className="chat-actions">
        <Button aria-pressed={pinnedOnly} onClick={() => setPinned(!pinnedOnly)}>Pinned only</Button>
        <Button aria-pressed={archived} onClick={() => setArchived(!archived)}>Archived</Button>
      </div>
      {result.isError && <p role="alert">Couldn’t load history. <Button onClick={() => void result.refetch()}>Retry</Button></p>}
      {result.isPending && <output>Searching…</output>}
      {result.data?.pages[0].chats.length === 0 && <p>No conversations found.</p>}
      {result.data?.pages.flatMap(page => page.chats).map(chat => (
        <Link key={chat.id} to="/" search={{ view: "chat", ask, subject, chat: String(chat.id) }}
          aria-current={selected === String(chat.id) ? "true" : undefined}>
          <strong>{chat.pinned && <Pin size={16} aria-label="Pinned" />}{chat.title}</strong>
          <small><ChatScope chat={chat} /> · {chat.settings?.harness} · <When at={chat.activity} />{chat.live && " · Working"}</small>
        </Link>
      ))}
      {result.hasNextPage && (
        <Button disabled={result.isFetching} onClick={() => void result.fetchNextPage()}>More conversations</Button>
      )}
    </div>
  );
}
