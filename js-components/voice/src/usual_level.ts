import type { Sensitivity } from "./transport.ts";

// How much quieter than the user someone has to be to be taken for another.
// slop-voice/accuracy/README.md has what each lets through.
const QUIETER_DB = 10;
// In a noisy place, at the price of more of what the user says themselves.
const NOISY_QUIETER_DB = 8;
const REMEMBERED = 9;
// What a sound with hardly any speech in it is quieter by, if most likely nobody
// said it to the page. On length alone, some that the user said would go too.
const SCRAP_QUIETER_DB = 6;
const SCRAP_MS = 256;

// UsualLevel is how loud the user has been in one conversation, to tell them
// from a voice further away. It takes the first voice there is for theirs.
export class UsualLevel {
  #levels: number[] = [];

  // isDistant reports whether something at that level, in dB, was somebody else.
  isDistant(level: number, sensitivity: Sensitivity): boolean {
    return level < this.#usual - (sensitivity === "low" ? NOISY_QUIETER_DB : QUIETER_DB);
  }

  // isScrap reports whether so much speech is most likely a piece of other talk
  // or a noise. It is never one before the user has been heard.
  isScrap(speechMs: number, level: number): boolean {
    return speechMs <= SCRAP_MS && level <= this.#usual - SCRAP_QUIETER_DB;
  }

  // add is something that the user seems to have said.
  add(level: number) {
    this.#levels = [...this.#levels, level].slice(-REMEMBERED);
  }

  // reset is for when the user says that this was them: they may have moved.
  reset(level: number) {
    this.#levels = [level];
  }

  // Nothing is quieter than -Infinity.
  get #usual() {
    if (!this.#levels.length) return -Infinity;
    const sorted = this.#levels.toSorted((a, b) => a - b);
    // Not the middle one, as other voices get in too, and they are quieter.
    return sorted[Math.round(0.75 * (sorted.length - 1))];
  }
}
