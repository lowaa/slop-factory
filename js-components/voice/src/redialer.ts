import { Backoff } from "./backoff.ts";
import { onReturn } from "./page_return.ts";
import type { ReadinessWatch } from "./readiness_watch.ts";
import type { OpenReason } from "./transport.ts";

// A connection that lasts this long wasn't lost at once.
const HELD_MS = 10_000;
// Where the server said no, or couldn't go on.
const FAILED_MS = 5_000;

type Reason = Exclude<OpenReason, "renewal">;

export interface RedialerPorts {
  readiness: ReadinessWatch;
  // Whether what the page wants of voice is ready.
  ready: () => boolean;
  // Opens a connection, and tells of it with dialled.
  dial: (reason: Reason) => void;
}

// Redialer has the page connected for as long as it is started: once voice is
// ready, and again after each loss. It opens connections, never microphones.
export class Redialer {
  readonly #ports: RedialerPorts;
  readonly #backoff = new Backoff();
  // Why a connection is wanted, while there is none.
  #wanted: Reason | undefined;
  #waiting: ReturnType<typeof setTimeout> | undefined;
  #holding: ReturnType<typeof setTimeout> | undefined;
  #stop: (() => void) | undefined;

  constructor(ports: RedialerPorts) {
    this.#ports = ports;
  }

  start() {
    if (this.#stop) return;
    this.#wanted = "first";
    const ready = this.#ports.readiness.subscribe(() => this.check());
    // Coming back has the readiness asked for too, and that connects.
    const returned = onReturn(() => this.#stopWaiting());
    this.#stop = () => {
      ready();
      returned();
    };
    this.check();
  }

  stop() {
    this.#stop?.();
    this.#stop = undefined;
    this.dialled();
  }

  // dialled is for every connection that is opened, whoever wanted it.
  dialled() {
    this.#wanted = undefined;
    this.#stopWaiting();
    clearTimeout(this.#holding);
  }

  opened() {
    this.#holding = setTimeout(() => this.#backoff.reset(), HELD_MS);
  }

  // lost is for a connection that ended by itself, or never opened.
  lost(failed: boolean) {
    this.dialled();
    if (!this.#stop) return;
    this.#wanted = "recovery";
    if (failed) this.#backoff.atLeast(FAILED_MS);
    this.#waiting = setTimeout(() => {
      this.#waiting = undefined;
      if (document.visibilityState === "visible") this.#ports.readiness.recheck();
    }, this.#backoff.next());
    // The page says at once whether it is all of voice that went.
    this.#ports.readiness.recheck();
  }

  #stopWaiting() {
    clearTimeout(this.#waiting);
    this.#waiting = undefined;
  }

  // check connects if it is time to. Call it when ready may have changed for
  // another reason than the readiness.
  check() {
    if (!this.#stop || !this.#wanted || this.#waiting !== undefined || !this.#ports.ready()) return;
    // Whoever comes back to a page has it connect then.
    if (this.#wanted === "recovery" && document.visibilityState !== "visible") return;
    this.#ports.dial(this.#wanted);
  }
}
