import type { HeldFor, HeldWords } from "./held";

// Long enough for the user to go on, or for a reply to begin.
const QUIET_MS = 3000;

// For the others, most likely nobody said them, or they were already heeded.
const worthTelling = new Set<HeldFor>(["brief", "distant", "choice"]);
const filler = /^(?:m+h*m*|u+[hm]+|h+u*[hm]+|a+h+|o+h+|e+r+m*)$/;

function isNoise(text: string) {
  const words = text.toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  return words.every(word => filler.test(word));
}

// HeldNews tells whoever isn't looking that something wasn't sent: once, and
// not again until they have done something about it. Otherwise a television
// could have it said every few minutes.
export class HeldNews {
  private readonly tell: (count: number) => void;
  private told = false;
  private readonly fresh = new Set<number>();
  // How many there are to tell of.
  private count = 0;
  private timer?: ReturnType<typeof setTimeout>;

  constructor(tell: (count: number) => void) {
    this.tell = tell;
  }

  heard({ key, why, text }: Pick<HeldWords, "key" | "why" | "text">) {
    if (worthTelling.has(why) && !isNoise(text)) this.fresh.add(key);
  }

  // dealtWith: the user knows of what is held.
  dealtWith() {
    this.told = false;
    this.fresh.clear();
    this.stop();
  }

  // look is for whenever something changes. quiet: it may be said now.
  look(quiet: boolean, held: readonly HeldWords[]) {
    this.count = held.filter(({ key }) => this.fresh.has(key)).length;
    if (quiet && this.count && !this.told) {
      this.timer ??= setTimeout(() => this.say(), QUIET_MS);
      return;
    }
    this.stop();
  }

  private stop() {
    clearTimeout(this.timer);
    this.timer = undefined;
  }

  private say() {
    const { count } = this;
    this.timer = undefined;
    this.told = true;
    this.fresh.clear();
    this.tell(count);
  }
}
