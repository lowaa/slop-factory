// PushQueue hands what is pushed to one reader, in order.
export class PushQueue<T> implements AsyncIterable<T> {
  readonly #items: T[] = [];
  #finished = false;
  #wake: (() => void) | undefined;

  push(item: T) {
    if (this.#finished) return;
    this.#items.push(item);
    this.#wake?.();
  }

  finish() {
    this.#finished = true;
    this.#wake?.();
  }

  async *[Symbol.asyncIterator]() {
    for (;;) {
      while (this.#items.length) yield this.#items.shift()!;
      if (this.#finished) return;
      // oxlint-disable-next-line no-await-in-loop -- waiting for the next item is the point
      await new Promise<void>(resolve => { this.#wake = resolve; });
    }
  }
}
