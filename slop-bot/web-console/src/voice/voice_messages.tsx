import { memo, useLayoutEffect, useRef } from "react";
import { Link } from "@slop-factory/router";
import MarkdownView from "@slop-factory/ui/markdown_view";
import { chatLink } from "../chat_link";
import type { VoiceMessage } from "./voice_chat";

const names: Record<string, string> = { user: "You", assistant: "Assistant", system: "System" };

const Message = memo(function Message({ role, text }: { role: string; text: string }) {
  return (
    <article data-role={role}>
      <strong>{names[role]}</strong>
      <MarkdownView text={text} renderLink={role === "assistant" ? chatLink : undefined} />
    </article>
  );
});

function toEnd(node: HTMLElement) {
  node.scrollTop = node.scrollHeight;
}

// The conversation since the page was opened, and a little before it.
export const VoiceMessages = memo(function VoiceMessages({ chat, messages }: { chat: string; messages: VoiceMessage[] }) {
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
      {shown.map(({ id, role, text }) => <Message key={id} role={role} text={text} />)}
    </section>
  );
});
