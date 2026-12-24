import { memo, useLayoutEffect, useRef } from "react";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import MarkdownView from "@slop-factory/ui/markdown_view";
import { Volume2 } from "lucide-react";
import { chatLink } from "../chat_link";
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
  read?: ReadAloud;
}

const Message = memo(function Message({ id, role, text, told, unspoken, read }: MessageProps) {
  return (
    <article data-role={role}>
      <strong>{names[role]}</strong>
      <MarkdownView text={text} renderLink={role === "assistant" ? chatLink : undefined} />
      {unspoken && <p className="voice-unspoken">Not spoken</p>}
      {read && role === "assistant" && (
        <div className="voice-read">
          <Button size="sm" variant="ghost" onClick={() => read(id, { moreDetail: false })}><Volume2 aria-hidden size={15} />{told ? "Read again" : "Read aloud"}</Button>
          {told && <Button size="sm" variant="ghost" onClick={() => read(id, { moreDetail: true })}>More detail aloud</Button>}
        </div>
      )}
    </article>
  );
});

function toEnd(node: HTMLElement) {
  node.scrollTop = node.scrollHeight;
}

// The conversation since the page was opened, and a little before it.
export const VoiceMessages = memo(function VoiceMessages({ chat, messages, told, unspoken, read }: {
  chat: string; messages: VoiceMessage[]; told: string[]; unspoken: readonly string[]; read?: ReadAloud;
}) {
  const list = useRef<HTMLElement>(null);
  // Whoever has scrolled back to read stays where they are.
  const following = useRef(true);
  const shown = messages.filter(({ role, text }) => role in names && text);
  useLayoutEffect(() => { if (following.current) toEnd(list.current!); });
  useLayoutEffect(() => {
    // The controls below grow and shrink.
    const observer = new ResizeObserver(() => { if (following.current) toEnd(list.current!); });
    observer.observe(list.current!);
    return () => observer.disconnect();
  }, []);
  return (
    // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- Keyboard users need to scroll it.
    <section className="voice-messages" aria-label="Conversation" tabIndex={0} ref={list} onScroll={event => {
      const { scrollHeight, clientHeight, scrollTop } = event.currentTarget;
      following.current = scrollHeight - clientHeight - scrollTop < 8;
    }}>
      <Link to="/" search={{ view: "chat", chat }}>Full history in Conversations</Link>
      {!shown.length && <p>Nothing here yet. Hold the button below and talk.</p>}
      {shown.map(({ id, role, text }) => <Message key={id} id={id} role={role} text={text} told={told.includes(id)} unspoken={unspoken.includes(id)} read={read} />)}
    </section>
  );
});
