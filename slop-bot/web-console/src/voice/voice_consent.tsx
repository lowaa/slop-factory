import { useId } from "react";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { Cloud } from "lucide-react";
import { going, sent, serviceKinds } from "./service_words";
import type { DeskState, VoiceDesk } from "./voice_desk";

const settingsOf = (chat: string) => ({ view: "voice", chat, panel: "settings" });

// Asked before anything goes to another machine for the first time.
export function VoiceConsent({ desk, state }: { desk: VoiceDesk; state: DeskState }) {
  const heading = useId();
  const open = state.personal.services.destinations.filter(({ agreed }) => !agreed);
  const needed = open.some(({ kind }) => kind === "transcription");
  return (
    <section className="voice-question" aria-labelledby={heading}>
      <h2 id={heading}>Let your words leave this machine?</h2>
      <p>This conversation uses services that aren’t on the machine Slop Voice runs on:</p>
      <ul>{open.map(to => <li key={to.consent}><strong>{serviceKinds[to.kind]}, {to.service}:</strong> {sent[to.kind]} {going(to)}.</li>)}</ul>
      <p>This browser remembers it for every conversation, until you stop allowing it in the voice settings.</p>
      <div className="voice-actions">
        <Link className="voice-link" to="/" search={settingsOf(state.chat!.id)}>Choose other services</Link>
        {!needed && <Button onClick={() => desk.goWithout()}>Keep replies on screen</Button>}
        <Button variant="primary" onClick={() => desk.allow()}>Allow</Button>
      </div>
    </section>
  );
}

// Shown for as long as the conversation uses another machine.
export function CloudMark({ state: { chat, personal } }: { state: DeskState }) {
  const hosts = [...new Set(personal.services.destinations.filter(({ agreed }) => agreed).map(({ host }) => host))];
  if (!hosts.length) return null;
  return <Link className="voice-link voice-cloud" to="/" search={settingsOf(chat!.id)}><Cloud aria-hidden size={17} />Uses {hosts.join(", ")}</Link>;
}
