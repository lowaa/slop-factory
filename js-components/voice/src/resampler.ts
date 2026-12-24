// How many zero crossings of the filter each side of a sample is made from,
// and how finely the filter is tabulated between two of them.
const CROSSINGS = 16;
const STEPS = 256;

// A windowed sinc: what is above the lower rate's range is removed, as it
// would otherwise come back as noise that isn't in the room.
const table = Float64Array.from({ length: CROSSINGS * STEPS + 1 }, (_, i) => {
  if (i === 0) return 1;
  const x = Math.PI * i / STEPS;
  return Math.sin(x) / x * (0.5 + 0.5 * Math.cos(x / CROSSINGS));
});

// Resampler turns a microphone's own rate into another, a piece at a time.
export class Resampler {
  readonly #step: number;
  readonly #cutoff: number;
  readonly #reach: number;
  #held: Float32Array;
  // Where the next output sample falls in #held.
  #at: number;

  constructor(from: number, to: number) {
    this.#step = from / to;
    this.#cutoff = Math.min(1, to / from) * 0.95;
    this.#reach = Math.ceil(CROSSINGS / this.#cutoff);
    this.#held = new Float32Array(this.#reach);
    this.#at = this.#reach;
  }

  push(input: Float32Array): Int16Array {
    const held = new Float32Array(this.#held.length + input.length);
    held.set(this.#held);
    held.set(input, this.#held.length);
    const count = Math.max(0, Math.ceil((held.length - this.#reach - this.#at) / this.#step));
    const out = Int16Array.from({ length: count }, (_, i) => this.#sample(held, this.#at + i * this.#step));
    this.#at += count * this.#step;
    const spent = Math.max(0, Math.floor(this.#at) - this.#reach);
    this.#held = held.slice(spent);
    this.#at -= spent;
    return out;
  }

  #sample(held: Float32Array, at: number) {
    let sum = 0;
    const end = Math.min(held.length - 1, Math.floor(at) + this.#reach);
    for (let i = Math.max(0, Math.ceil(at) - this.#reach); i <= end; i++) {
      sum += held[i] * (table[Math.round(Math.abs(at - i) * this.#cutoff * STEPS)] ?? 0);
    }
    return Math.max(-0x8000, Math.min(0x7fff, Math.round(sum * this.#cutoff * 0x7fff)));
  }
}
