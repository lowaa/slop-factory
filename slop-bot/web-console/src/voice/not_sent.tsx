import Button from "@slop-factory/ui/button";
import { SendHorizontal } from "lucide-react";
import { reasons } from "./held_reasons";
import type { DeskState, VoiceDesk } from "./voice_desk";
import "./not_sent.scss";

// What hands-free held back and was dismissed or left, the latest first. Each
// goes to the conversation it was said in, which may be another than this.
export function NotSent({ desk, state: { unsent, chat } }: { desk: VoiceDesk; state: DeskState }) {
  if (!unsent.length) return null;
  return (
    <section className="voice-not-sent" aria-labelledby="voice-not-sent">
      <h2 id="voice-not-sent">Not sent</h2>
      <p>Heard hands-free since this page was loaded. The last 20 are kept here, and nowhere else.</p>
      <ul>
        {unsent.toReversed().map(({ key, text, why, chat: to }) => (
          <li key={key}>
            <p>“{text}” <small>{reasons[why]}{to.id !== chat?.id && ` Said to “${to.title}”.`}</small></p>
            <Button aria-label={`Send “${text}”`} title="Send" onClick={() => desk.sendHeld(key)}><SendHorizontal aria-hidden size={20} /></Button>
          </li>
        ))}
      </ul>
    </section>
  );
}
