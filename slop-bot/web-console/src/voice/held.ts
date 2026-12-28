import type { Doubt } from "@slop-factory/voice";
import { orderIn } from "./held_orders";
import type { Utterance } from "./outbox";
import { isYesOrNo } from "./repeats";
import { mayBeStop, spokenOrder } from "./spoken_order";

// Why the words may not be the user's to send. distant: they were much quieter
// than the user usually is. stop: the user may have said "stop".
export type Stray = Extract<Doubt["reason"], "brief" | "made_up"> | "distant" | "stop";

// Why nobody may have meant words for the agent. repeated: they may be the last
// answer to the page, said again. choice: they choose one of several chats, and
// the page isn't listening for that.
export type HeldFor = Stray | "repeated" | "choice";

export interface HeldWords extends Utterance {
  key: number;
  why: HeldFor;
  // How loud they were, in dB, if known.
  level?: number;
  // The turn that was running as they were said.
  turn?: string;
}

// strayIn is why the words may not be the user's, as Slop Voice has it.
export function strayIn(doubts: Doubt[]) {
  return doubts.map(({ reason }) => reason).find(reason => reason === "brief" || reason === "made_up");
}

// isNobodys reports whether words that are held back needn't be shown. An order
// or an answer is: whoever gave it has to know that it wasn't taken.
export function isNobodys(words: Utterance, why: HeldFor) {
  const { text, scrap } = words;
  return !!scrap && (why === "brief" || why === "made_up" || why === "distant") &&
    !spokenOrder(text) && !mayBeStop(text, true) && !isYesOrNo(text) && !orderIn(words);
}

// For the others, most likely nobody said them, or they were already heeded.
const worthTelling = new Set<HeldFor>(["brief", "distant", "choice"]);
const filler = /^(?:m+h*m*|u+[hm]+|h+u*[hm]+|a+h+|o+h+|e+r+m*)$/;

export function isNoise(text: string) {
  const words = text.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  return words.every(word => filler.test(word));
}

// isNews reports whether somebody who isn't looking would want to know of it.
export const isNews = ({ why, text }: Pick<HeldWords, "why" | "text">) => worthTelling.has(why) && !isNoise(text);
