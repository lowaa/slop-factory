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
const mostUnsent = 20;
// Long enough to see it, or to hear that it is there, and do something about it.
const CLEARS_AFTER_MS = 120_000;

// strayIn is why the words may not be the user's, as Slop Voice has it.
export function strayIn(doubts: Doubt[]) {
  return doubts.map(({ reason }) => reason).find(reason => reason === "brief" || reason === "made_up");
}

// Held is what an open microphone heard that wasn't sent, as it may not have
// been meant for it. Unlike a question it holds nothing up: the user can send
// it, or go on talking. What is dismissed, left for long or most
// likely nobody's can still be sent from the unsent. All of it is only ever in memory.
export class Held {
  private readonly changed: () => void;
  private words: readonly HeldWords[] = [];
  private gone: readonly HeldWords[] = [];
  private keys = 0;
  private resting = false;
  private readonly timers = new Map<number, ReturnType<typeof setTimeout>>();

  constructor(changed: () => void) {
    this.changed = changed;
  }

  get all() {
    return this.words;
  }

  get unsent() {
    return this.gone;
  }

  get newest() {
    return this.words.at(-1)?.key;
  }

  add(words: Omit<HeldWords, "key">): HeldWords {
    const one = { ...words, key: ++this.keys };
    this.words = [...this.words, one];
    this.time(one);
    this.putAway(this.words.slice(0, -most));
    return one;
  }

  // bury puts words straight among the unsent, as nobody needs to see them.
  bury(words: Omit<HeldWords, "key">) {
    this.putAway([{ ...words, key: ++this.keys }]);
  }

  has(key: number) {
    return this.words.some(words => words.key === key);
  }

  // find looks among the unsent too.
  find(key: number) {
    return [...this.words, ...this.gone].find(words => words.key === key);
  }

  // dismiss puts one away, or with all those that came before it too, and
  // reports how many there were.
  dismiss(key: number, all = false) {
    const those = this.words.filter(words => words.key === key || (all && words.key < key));
    this.putAway(those);
    return those.length;
  }

  // take is for what is sent after all, wherever it is.
  take(key: number) {
    const found = this.find(key);
    this.remove(found ? [found] : []);
    this.gone = this.gone.filter(words => words !== found);
    this.changed();
    return found;
  }

  clear() {
    this.putAway(this.words);
  }

  // rest keeps all of it where it is for as long as the user is looking at it,
  // or can't. After that they have the whole time again.
  rest(resting: boolean) {
    if (resting === this.resting) return;
    this.resting = resting;
    for (const words of this.words) this.time(words);
  }

  private time(words: HeldWords) {
    clearTimeout(this.timers.get(words.key));
    this.timers.delete(words.key);
    if (!this.resting) this.timers.set(words.key, setTimeout(() => this.putAway([words]), CLEARS_AFTER_MS));
  }

  private putAway(those: readonly HeldWords[]) {
    this.remove(those);
    this.gone = [...this.gone, ...those].slice(-mostUnsent);
    this.changed();
  }

  private remove(those: readonly HeldWords[]) {
    for (const { key } of those) {
      clearTimeout(this.timers.get(key));
      this.timers.delete(key);
    }
    this.words = this.words.filter(words => !those.includes(words));
  }
}
