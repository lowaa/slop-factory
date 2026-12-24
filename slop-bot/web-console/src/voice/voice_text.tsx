import Button from "@slop-factory/ui/button";
import type { DeskState, VoiceDesk } from "./voice_desk";

// Typing in place of talking, by the same rules.
export function VoiceText({ desk, state: { chat, draft, following } }: {
  desk: Pick<VoiceDesk, "type" | "sendTyped" | "unlock">; state: Pick<DeskState, "chat" | "draft" | "following">;
}) {
  if (draft === undefined) return null;
  const live = following === "live";
  return (
    <form className="voice-text" onSubmit={event => {
      event.preventDefault();
      desk.unlock();
      desk.sendTyped();
    }}>
      <textarea aria-label={`Type to ${chat!.title}`} placeholder="Type a message" rows={2} value={draft} onChange={event => desk.type(event.target.value)} />
      <Button type="submit" disabled={!live || !draft.trim()}>Send</Button>
      {!live && <small>You can send this once the conversation is connected again.</small>}
    </form>
  );
}

// For a prompt that was on its way as the phone reloaded the page.
export function VoiceUnsure({ desk }: { desk: VoiceDesk }) {
  return (
    <section className="voice-question" aria-labelledby="voice-unsure">
      <h2 id="voice-unsure">Your last message may not have arrived</h2>
      <p>This page was reloaded while it was being sent, and its words weren’t kept. If it isn’t in the full history of the conversation, say or type it again.</p>
      <div className="voice-actions"><Button onClick={() => desk.settleUnsure()}>OK</Button></div>
    </section>
  );
}
