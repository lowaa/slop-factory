import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import type { Doubt } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import { ticketDetail } from "../queries";
import { ticketReferences, type Reference } from "./ticket_references";
import type { Question } from "./outbox";

function Ticket({ id, named }: Reference) {
  const { data, error } = useQuery(ticketDetail(id));
  if (data?.ticket) return <li><strong>#{id}</strong> {data.ticket.title}</li>;
  if (!named) return null;
  if (error && ConnectError.from(error).code === Code.NotFound) return <li><strong>#{id}</strong> There is no ticket with this number.</li>;
  return <li><strong>#{id}</strong></li>;
}

// Which tickets a text names, by title: a number that was misheard still
// looks like a ticket's.
export function TicketsNamed({ text }: { text: string }) {
  const references = ticketReferences(text);
  if (!references.length) return null;
  return <ul className="voice-tickets" aria-label="Tickets named">{references.map(r => <Ticket key={r.id} {...r} />)}</ul>;
}

const doubtText: Record<Doubt["reason"], (words: string) => string> = {
  unclear: words => `“${words}” may have been misheard.`,
  corrected: words => `You gave more than one number. Is ${words} right?`,
  critical: words => `This can be hard to undo. Is ${words} right?`,
};

const headings: Record<Question["why"], string> = {
  doubts: "Is this right?",
  moved: "Send this to the other conversation?",
  continue: "Start a new session?",
  refused: "That wasn’t sent",
  unknown: "Couldn’t confirm that was sent",
};

const refusals: Partial<Record<NonNullable<Question["reason"]>, string>> = {
  busy: "All turns or queue slots are busy. Try again in a moment.",
  missing: "The conversation isn’t available any more.",
  unreachable: "Slop-bot didn’t answer. Check the connection, then try again.",
};

function explanation({ why, reason, chat }: Question) {
  switch (why) {
    case "doubts": return undefined;
    case "moved": return `You said it to “${chat.title}”, and have opened another conversation since.`;
    case "continue": return "The agent’s last session can’t be resumed. A new one starts with a limited excerpt of this conversation. Check for unfinished work first.";
    case "refused": return (reason && refusals[reason]) ?? "The conversation changed as it was sent. Check it, then try again.";
    case "unknown": return "It may have arrived. Trying again is safe: it can’t be sent twice.";
  }
}

const actions: Record<Question["why"], string> = {
  doubts: "Send", moved: "Send", continue: "Start and send", refused: "Try again", unknown: "Try again",
};

// Give it a key of the question's own and why it is asked, so that each asking
// starts afresh.
export function VoiceQuestion({ question, answer, forget }: {
  question: Question; answer: (text: string) => void; forget: () => void;
}) {
  const { why, doubts, chat } = question;
  const [text, setText] = useState(question.text);
  const heading = useRef<HTMLHeadingElement>(null);
  // Not the text, which would open a phone's keyboard over the question.
  useEffect(() => { heading.current?.focus(); }, []);
  const more = explanation(question);
  return (
    <form className="voice-question" aria-labelledby="voice-question" onSubmit={event => {
      event.preventDefault();
      answer(text);
    }}>
      <h2 id="voice-question" ref={heading} tabIndex={-1}>{headings[why]}</h2>
      {more && <p>{more}</p>}
      {why === "doubts" && (
        // oxlint-disable-next-line react/no-array-index-key -- the same words may be doubted twice
        <ul>{doubts.map(({ words, reason }, i) => <li key={i}>{doubtText[reason](words)}</li>)}</ul>
      )}
      <textarea aria-label={`Message to ${chat.title}`} rows={2} value={text} readOnly={why === "unknown"}
        onChange={event => setText(event.target.value)} />
      <TicketsNamed text={text} />
      <div className="voice-actions">
        <Button onClick={forget}>Discard</Button>
        <Button type="submit" variant="primary" disabled={!text.trim()}>{actions[why]}</Button>
      </div>
    </form>
  );
}
