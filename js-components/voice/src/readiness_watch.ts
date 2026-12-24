import { Backoff } from "./backoff.ts";
import { onReturn } from "./page_return.ts";
import type { Readiness, VoiceTransport } from "./transport.ts";

// While models load: soon enough, and the server is there to be asked.
const LOADING_MS = 5_000;

// ReadinessWatch knows whether voice can be used, for as long as anyone asks.
// While it can't, it asks again now and then, so that voice appears by itself
// when Slop Voice has started or loaded its models.
export class ReadinessWatch {
  readonly #transport: Pick<VoiceTransport, "readiness">;
  readonly #listeners = new Set<() => void>();
  #readiness: Readiness | undefined;
  #timer: ReturnType<typeof setTimeout> | undefined;
  #asking: AbortController | undefined;
  #returned: (() => void) | undefined;
  readonly #backoff = new Backoff();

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
    this.#returned = onReturn(() => {
      this.#backoff.reset();
      this.recheck();
    });
    this.recheck();
  }

  #stop() {
    this.#returned?.();
    clearTimeout(this.#timer);
    this.#asking?.abort();
  }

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
    if (answer.status === "ready" || answer.status === "not_ready") this.#backoff.reset();
    if (answer.status !== "ready") this.#timer = setTimeout(this.#again, answer.status === "not_ready" ? LOADING_MS : this.#backoff.next());
    for (const listener of this.#listeners) listener();
  }

  // A hidden page asks nothing: it asks when it is shown.
  readonly #again = () => {
    if (document.visibilityState === "visible") this.recheck();
  };
}
