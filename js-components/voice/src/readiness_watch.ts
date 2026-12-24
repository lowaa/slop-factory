import type { Readiness, VoiceTransport } from "./transport.ts";

const RETRY_MS = 10_000;

// ReadinessWatch knows whether voice can be used, for as long as anyone asks.
// While it can't, it asks again now and then, so that voice appears by itself
// when Slop Voice has started or loaded its models.
export class ReadinessWatch {
  readonly #transport: Pick<VoiceTransport, "readiness">;
  readonly #listeners = new Set<() => void>();
  #readiness: Readiness | undefined;
  #timer: ReturnType<typeof setTimeout> | undefined;
  #asking: AbortController | undefined;

  constructor(transport: Pick<VoiceTransport, "readiness">) {
    this.#transport = transport;
  }

  // Undefined until the first answer.
  readonly snapshot = () => this.#readiness;

  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    if (this.#listeners.size === 1) this.#start();
    return () => {
      this.#listeners.delete(listener);
      if (!this.#listeners.size) this.#stop();
    };
  };

  // recheck asks now, as after a session was lost.
  readonly recheck = () => {
    if (!this.#listeners.size) return;
    clearTimeout(this.#timer);
    this.#asking?.abort();
    void this.#ask();
  };

  #start() {
    globalThis.addEventListener("focus", this.recheck);
    globalThis.addEventListener("online", this.recheck);
    document.addEventListener("visibilitychange", this.#shown);
    this.recheck();
  }

  #stop() {
    globalThis.removeEventListener("focus", this.recheck);
    globalThis.removeEventListener("online", this.recheck);
    document.removeEventListener("visibilitychange", this.#shown);
    clearTimeout(this.#timer);
    this.#asking?.abort();
  }

  readonly #shown = () => {
    if (document.visibilityState === "visible") this.recheck();
  };

  async #ask() {
    const asking = new AbortController();
    this.#asking = asking;
    let answer: Readiness;
    try {
      answer = await this.#transport.readiness(asking.signal);
    } catch {
      if (asking.signal.aborted) return;
      answer = { status: "unreachable" };
    }
    if (asking.signal.aborted) return;
    this.#readiness = answer;
    if (answer.status !== "ready") this.#timer = setTimeout(this.#again, RETRY_MS);
    for (const listener of this.#listeners) listener();
  }

  // A hidden page asks nothing: it asks when it is shown.
  readonly #again = () => {
    if (document.visibilityState === "visible") this.recheck();
  };
}
