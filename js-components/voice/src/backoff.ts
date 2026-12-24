const FIRST_MS = 500;
const LONGEST_MS = 30_000;

// Backoff is how long to wait before each attempt: twice as long as the last
// time, less a random part, so that many pages don't come back as one.
export class Backoff {
  #delay = FIRST_MS;

  next(): number {
    const delay = this.#delay;
    this.#delay = Math.min(delay * 2, LONGEST_MS);
    return delay * (1 - Math.random() / 4);
  }

  // atLeast skips the short waits, for what trying at once won't mend.
  atLeast(ms: number) {
    this.#delay = Math.max(this.#delay, ms);
  }

  reset() {
    this.#delay = FIRST_MS;
  }
}
