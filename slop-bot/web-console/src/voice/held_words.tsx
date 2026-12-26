import { useEffect, useState } from "react";
import Button from "@slop-factory/ui/button";
import { ChevronDown, ChevronUp, SendHorizontal, Trash2 } from "lucide-react";
import type { HeldFor, HeldWords } from "./held";
import type { VoiceDesk } from "./voice_desk";

const reasons: Record<HeldFor, string> = {
  brief: "Too short to be sure of.",
  made_up: "Sometimes written down when nobody said it.",
  distant: "Quieter than usual.",
  repeated: "You had just answered a question.",
  choice: "You had just asked for another conversation.",
  stop: "It may have been “Stop”.",
};

// As long as it takes to see that other words are there now.
const SETTLES_MS = 500;

// useSettled is whether what is shown has been there for long enough to be
// what a tap was meant for. The words change by themselves, and a finger may
// be on its way to those that were there.
function useSettled(shown: string) {
  const [settled, setSettled] = useState<string>();
  useEffect(() => {
    const timer = setTimeout(() => setSettled(shown), SETTLES_MS);
    return () => clearTimeout(timer);
  }, [shown]);
  return settled === shown;
}

// What hands-free heard and didn't send: the newest, and the others at a tap.
// It asks for nothing, so it takes no focus and the microphone stays on.
export function HeldBack({ desk, held }: { desk: VoiceDesk; held: readonly HeldWords[] }) {
  const [open, setOpen] = useState(false);
  const others = held.length - 1;
  // The next ones to be held don't open by themselves.
  if (open && others < 1) setOpen(false);
  const all = open && others > 0;
  const shown = all ? held.toReversed() : held.slice(-1);
  // Not disabled, which would take the focus from a button and give nothing to
  // a keyboard that scrolls the list.
  const settled = useSettled(shown.map(({ key }) => key).join());
  return (
    <div className="voice-held">
      <div role="log" aria-label="Heard, but not sent">
        {shown.map(({ key, text, why }) => (
          <div key={key} data-words={key}>
            <p>“{text}” <small>Not sent. {reasons[why]}</small></p>
            <Button variant="ghost" aria-label={`Dismiss “${text}”`} title="Dismiss" aria-disabled={!settled} onClick={() => { if (settled) desk.dropHeldWords(key); }}><Trash2 aria-hidden size={19} /></Button>
            <Button aria-label={`Send “${text}”`} title="Send" aria-disabled={!settled} onClick={() => { if (settled) desk.sendHeld(key); }}><SendHorizontal aria-hidden size={20} /></Button>
          </div>
        ))}
      </div>
      {others > 0 && (
        <Button variant="ghost" size="sm" aria-expanded={all} onClick={() => setOpen(!all)}>
          {all ? <ChevronDown aria-hidden size={16} /> : <ChevronUp aria-hidden size={16} />}{all ? "Show only the newest" : `${others} more not sent`}
        </Button>
      )}
    </div>
  );
}
