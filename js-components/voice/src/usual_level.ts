import type { Sensitivity } from "./transport.ts";

// How much quieter than the user someone has to be to be taken for another.
// slop-voice/accuracy/README.md has what each lets through.
const QUIETER_DB = 10;
// In a noisy place, at the price of more of what the user says themselves.
const NOISY_QUIETER_DB = 8;
const REMEMBERED = 9;

// UsualLevel is how loud the user has been in one conversation, to tell them
// from a voice further away. It takes the first voice there is for theirs.
export class UsualLevel {
  #levels: number[] = [];

  // isDistant reports whether something at that level, in dB, was somebody else.
  isDistant(level: number, sensitivity: Sensitivity): boolean {
    if (!this.#levels.length) return false;
    const sorted = this.#levels.toSorted((a, b) => a - b);
    // Not the middle one, as other voices get in too, and they are quieter.
    const usual = sorted[Math.round(0.75 * (sorted.length - 1))];
    return level < usual - (sensitivity === "low" ? NOISY_QUIETER_DB : QUIETER_DB);
  }

  // add is something that the user seems to have said.
  add(level: number) {
    this.#levels = [...this.#levels, level].slice(-REMEMBERED);
  }

  // reset is for when the user says that this was them: they may have moved.
  reset(level: number) {
    this.#levels = [level];
  }
}
