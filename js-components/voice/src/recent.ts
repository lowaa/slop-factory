// Recent is the last of the microphone's audio, up to a limit.
export class Recent {
  readonly #limit: number;
  #chunks: Int16Array[] = [];
  #length = 0;

  constructor(limit: number) {
    this.#limit = limit;
  }

  add(samples: Int16Array) {
    this.#chunks.push(samples.slice(-this.#limit));
    this.#length += this.#chunks.at(-1)!.length;
    while (this.#length - this.#chunks[0].length >= this.#limit) this.#length -= this.#chunks.shift()!.length;
  }

  // The last of it, at most limit samples.
  samples(limit = this.#limit): Int16Array {
    const all = new Int16Array(this.#length);
    let at = 0;
    for (const chunk of this.#chunks) {
      all.set(chunk, at);
      at += chunk.length;
    }
    return all.slice(-limit);
  }

  keep(limit: number) {
    const last = this.samples(limit);
    this.clear();
    if (last.length) this.add(last);
  }

  clear() {
    this.#chunks = [];
    this.#length = 0;
  }
}
