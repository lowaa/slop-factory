import type { Doubt } from "@slop-factory/voice";
import type { Utterance } from "./outbox";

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

// Nobody goes back further than this through what they didn't mean.
const most = 8;

// strayIn is why the words may not be the user's, as Slop Voice has it.
export function strayIn(doubts: Doubt[]) {
  return doubts.map(({ reason }) => reason).find(reason => reason === "brief" || reason === "made_up");
}

// Held is what an open microphone heard that wasn't sent, as it may not have
// been meant for it. Unlike a question it holds nothing up: the user can send
// it, or go on talking.
export class Held {
  private words: readonly HeldWords[] = [];
  private keys = 0;

  get all() {
    return this.words;
  }

  add(words: Omit<HeldWords, "key">) {
    this.words = [...this.words, { ...words, key: ++this.keys }].slice(-most);
  }

  take(key: number) {
    const found = this.words.find(words => words.key === key);
    this.words = this.words.filter(words => words !== found);
    return found;
  }

  clear() {
    this.words = [];
  }
}
