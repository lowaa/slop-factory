import { memo, useLayoutEffect, useRef, useState } from "react";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import MarkdownView from "@slop-factory/ui/markdown_view";
import { ArrowDown, Volume2 } from "lucide-react";
import { chatLink } from "../chat_link";
import { Follower } from "../follower";
import type { VoiceMessage } from "./voice_chat";

const names: Record<string, string> = { user: "You", assistant: "Assistant", system: "System" };

// ReadAloud is what can be asked of a reply. told: it was read aloud already.
export type ReadAloud = (id: string, how: { moreDetail: boolean }) => void;

interface MessageProps {
  id: string;
  role: string;
  text: string;
  told: boolean;
  // It should have been read aloud, and wasn't.
  unspoken: boolean;
  read: ReadAloud;
  // Disabled rather than taken away: this changes with every press of the
  // button to talk, and must not move the text.
  readable: boolean;
}

const Message = memo(function Message({ id, role, text, told, unspoken, read, readable }: MessageProps) {
  return (
    <article data-role={role}>
      <strong>{names[role]}</strong>
      <MarkdownView text={text} renderLink={role === "assistant" ? chatLink : undefined} />
      {unspoken && <p className="voice-unspoken">Not spoken</p>}
      {role === "assistant" && (
        <div className="voice-read">
          <Button size="sm" variant="ghost" disabled={!readable} onClick={() => read(id, { moreDetail: false })}><Volume2 aria-hidden size={15} />{told ? "Read again" : "Read aloud"}</Button>
          {told && <Button size="sm" variant="ghost" disabled={!readable} onClick={() => read(id, { moreDetail: true })}>More detail aloud</Button>}
        </div>
      )}
    </article>
  );
});

// Whether the list follows its end, and the message that was last when it
// stopped.
function useFollowing(last: string | undefined) {
  const list = useRef<HTMLElement>(null);
  const follower = useRef<Follower>(null);
  const [left, setLeft] = useState<{ last?: string }>();
  const latest = useRef(last);
  useLayoutEffect(() => {
    const made = new Follower(list.current!, true, following => setLeft(following ? undefined : { last: latest.current }));
    follower.current = made;
    return () => made.close();
  }, []);
  useLayoutEffect(() => {
    // Before the new message counts as seen: the user may have scrolled since.
    follower.current!.settle();
    latest.current = last;
  });
  return {
    list, away: !!left, unseen: !!left && left.last !== last,
    scrolled: () => follower.current!.scrolled(),
    jump: () => {
      follower.current!.follow(true);
      setLeft(undefined);
      // The button goes, and would take the keyboard's place with it.
      list.current!.focus({ preventScroll: true });
    },
  };
}

// The conversation since the page was opened, and a little before it.
export const VoiceMessages = memo(function VoiceMessages({ chat, messages, told, unspoken, read, readable }: {
  chat: string; messages: VoiceMessage[]; told: readonly string[]; unspoken: readonly string[]; read: ReadAloud; readable: boolean;
}) {
  const shown = messages.filter(({ role, text }) => role in names && text);
  const { list, away, unseen, scrolled, jump } = useFollowing(shown.at(-1)?.id);
  return (
    <div className="voice-conversation">
      {/* oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- Keyboard users need to scroll it. */}
      <section className="voice-messages" aria-label="Conversation" tabIndex={0} ref={list} onScroll={scrolled}>
        <Link to="/" search={{ view: "chat", chat }}>Full history in Conversations</Link>
        {!shown.length && <p>Nothing here yet. Hold the button below and talk.</p>}
        {shown.map(({ id, role, text }) => <Message key={id} id={id} role={role} text={text} told={told.includes(id)} unspoken={unspoken.includes(id)} read={read} readable={readable} />)}
      </section>
      {away && (
        <Button className="voice-latest" variant="tonal" size="sm" onClick={jump}>
          <ArrowDown aria-hidden size={16} />Jump to latest{unseen && " (New messages)"}
        </Button>
      )}
    </div>
  );
});
