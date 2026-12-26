import Button from "@slop-factory/ui/button";
import type { HeldFor, HeldWords } from "./held";
import type { VoiceDesk } from "./voice_desk";

const reasons: Record<HeldFor, string> = {
  brief: "Too short to be sure of.",
  made_up: "Sometimes written down when nobody said it.",
  distant: "Much quieter than you usually are.",
  repeated: "You had just answered a question.",
  choice: "You had just asked for another conversation.",
  stop: "It may have been “Stop”.",
};

// What hands-free heard and didn't send. It asks for nothing, so it takes no
// focus and the microphone stays on.
export function HeldBack({ desk, held }: { desk: VoiceDesk; held: readonly HeldWords[] }) {
  return (
    <div className="voice-held" role="log" aria-label="Heard, but not sent">
      {held.map(({ key, text, why }) => (
        <div key={key}>
          <p>“{text}” <small>Not sent. {reasons[why]}</small></p>
          <Button aria-label={`Dismiss “${text}”`} onClick={() => desk.dropHeldWords(key)}>Dismiss</Button>
          <Button aria-label={`Send “${text}”`} onClick={() => desk.sendHeld(key)}>Send</Button>
        </div>
      ))}
    </div>
  );
}
