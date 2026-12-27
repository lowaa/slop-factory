import { useEffect, useRef, useState, type ReactNode } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { Plus } from "lucide-react";
import type { Ticket } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import { chatOptions } from "../chat_api";
import { NewChat } from "../new_chat";
import { When } from "../work";
import { BackToTalking } from "./back_to_talking";
import { CommandCard } from "./command_card";
import { isOfList } from "./command_question";
import { Announcement, Renamable } from "./rename";
import type { ChatState } from "./voice_chat";
import { isForVoice, type Desk, type DeskState } from "./desk";
import { scopeName } from "./wording";
import "../chat.scss";

const marks = { waiting: "Waiting for your answer", working: "Working", new: "New since you left" };

function Entry({ desk, chat, selected, renamed }: { desk: Desk; chat: ChatState; selected: boolean; renamed: () => void }) {
  const news = desk.news(chat);
  return (
    <Renamable desk={desk} chat={chat} label={`Rename ${chat.title}`} renamed={renamed}>
      <Link to="/" search={{ view: "voice", chat: chat.id }} aria-current={selected ? "true" : undefined} onClick={() => desk.unlock()}>
        <strong>{chat.title}</strong>
        <small>{scopeName(chat.scope)} · <When at={chat.activity} />{news && <> · <b>{marks[news]}</b></>}</small>
      </Link>
    </Renamable>
  );
}

function Making({ desk, selected, seeking }: { desk: Desk; selected: string; seeking: boolean }) {
  return (
    <>
      <h2>Conversations</h2>
      <div className="chat-actions">
        <Button variant="primary" disabled={seeking} onClick={() => { desk.createChat(); }}>
          <Plus aria-hidden size={17} />{seeking ? "Starting…" : "New conversation"}
        </Button>
        <Link className="voice-link" to="/" search={{ view: "voice", chat: selected, panel: "new" }}>More options</Link>
      </div>
    </>
  );
}

// What is asked over the list, with the chats that it doesn't offer below it.
function Asking({ desk, state, more }: { desk: Desk; state: DeskState; more: boolean }) {
  const { command } = state;
  if (!command) return null;
  return (
    <>
      <CommandCard key={command.key} question={{ ...command, aloud: isForVoice(state) }} desk={desk} handsFree />
      {more && <h2>The rest</h2>}
    </>
  );
}

// besides leaves out what a question over the list offers, and the open chat, as the
// names that it doesn't read out have to fit on a phone.
function besides(command: DeskState["command"], selected: string, chats: ChatState[]) {
  if (!command || !("choices" in command.ask) || !isOfList(command)) return chats;
  const offered = new Set([selected, ...command.ask.choices.map(({ id }) => id)]);
  return chats.filter(({ id }) => !offered.has(id));
}

// The chats to talk to, the last used first. Choosing one leaves the others
// at work. controls: those of the microphone, for as long as the page asks aloud
// which one.
export function ChatSwitcher({ desk, selected, state, controls }: { desk: Desk; selected: string; state: DeskState; controls: ReactNode }) {
  const { command, seeking, named } = state;
  const [search, setSearch] = useState("");
  const { data, isError, isPending, isFetching, hasNextPage, fetchNextPage, refetch } = useInfiniteQuery({
    queryKey: ["voice-chats", search], gcTime: 0, initialPageParam: "",
    queryFn: ({ signal, pageParam }) => desk.chats.list({ recent: true, search, page: pageParam }, signal),
    getNextPageParam: page => page.next,
  });
  const listed = useRef(named);
  useEffect(() => {
    if (listed.current !== named) void refetch();
    listed.current = named;
  }, [named, refetch]);
  const chats = besides(command, selected, data?.pages.flatMap(page => page.chats) ?? []);
  const asks = isOfList(command);
  return (
    <div className="chat"><div className="chat-form voice-chats">
      <BackToTalking chat={selected} />
      {asks ? <Asking desk={desk} state={state} more={chats.length > 0} /> : <Making desk={desk} selected={selected} seeking={seeking} />}
      <Announcement desk={desk} state={state} undone={() => void refetch()} />
      {command?.ask.kind === "unconfirmed" && <CommandCard key={command.key} question={command} desk={desk} />}
      {!asks && <label>Search titles and messages
        <input type="search" value={search} maxLength={1024} onChange={event => setSearch(event.target.value)} />
      </label>}
      {isError && <p role="alert">Couldn’t load the conversations. <Button onClick={() => void refetch()}>Retry</Button></p>}
      {isPending && <output>Searching…</output>}
      {!chats.length && !asks && data && <p>No conversations found.</p>}
      {chats.map(chat => <Entry key={chat.id} desk={desk} chat={chat} selected={chat.id === selected} renamed={() => void refetch()} />)}
      {hasNextPage && <Button disabled={isFetching} onClick={() => void fetchNextPage()}>More conversations</Button>}
    </div>
    {asks && <section className="voice-controls" aria-label="Talk">{controls}</section>}
    </div>
  );
}

export function NewVoiceChat({ tickets, chat }: { tickets: Ticket[]; chat?: string }) {
  const { data, isError, refetch } = useQuery(chatOptions);
  return (
    <div className="chat"><div className="voice-chats">
      <BackToTalking chat={chat} />
      {isError && <p role="alert">Couldn’t load the options. <Button onClick={() => void refetch()}>Retry</Button></p>}
      {data && <NewChat options={data} tickets={tickets} view="voice" />}
    </div></div>
  );
}
