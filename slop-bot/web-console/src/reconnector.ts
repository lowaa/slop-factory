// The daemon sends a checkpoint every five seconds, even when idle.
const silenceMs = 15000;
const firstDelayMs = 500;
const longestDelayMs = 10000;

export interface Heard {
  // The stream should now be sending: reconnect if it goes silent.
  expect(): void;
  // A batch arrived, so the connection works.
  batch(): void;
}

export interface Connection {
  // Reads until the connection is lost. Resolves true to finish for good.
  read(signal: AbortSignal, heard: Heard): Promise<boolean>;
  status(status: "connecting" | "offline" | "lost"): void;
  failed(error: unknown): "retry" | "restart" | "stop";
  finished?(): boolean;
  stopped?(): void;
}

// Keeps one read going through lost connections, silent streams and page
// suspension. It only ever ends subscriptions, never the work they report.
export class Reconnector {
  private readonly connection: Connection;
  private readonly background: boolean;
  private watching = false;
  private stream?: AbortController;
  private timer?: ReturnType<typeof setTimeout>;
  private delay = firstDelayMs;
  private heardAt = 0;

  // In the background a stream is normally dropped, as nobody can see it.
  // Something heard, not seen, asks to keep it.
  constructor(connection: Connection, { background = false } = {}) {
    this.connection = connection;
    this.background = background;
  }

  watch() {
    this.watching = true;
    this.connect();
    const wake = this.background ? this.wake : this.connect;
    document.addEventListener("visibilitychange", wake);
    window.addEventListener("pageshow", wake);
    window.addEventListener("online", this.connect);
    window.addEventListener("offline", this.connect);
    window.addEventListener("pagehide", this.stop);
    return () => {
      this.watching = false;
      this.stop();
      document.removeEventListener("visibilitychange", wake);
      window.removeEventListener("pageshow", wake);
      window.removeEventListener("online", this.connect);
      window.removeEventListener("offline", this.connect);
      window.removeEventListener("pagehide", this.stop);
    };
  }

  private readonly stop = () => {
    clearTimeout(this.timer);
    this.stream?.abort();
    this.stream = undefined;
    this.connection.stopped?.();
  };

  // A suspended page's timers stop too, so its silence limit may be overdue.
  private readonly wake = () => {
    if (document.hidden) return;
    if (!this.stream || Date.now() - this.heardAt >= silenceMs) this.connect();
  };

  readonly connect = () => {
    this.stop();
    if (!this.watching || (document.hidden && !this.background) || this.connection.finished?.()) return;
    if (!navigator.onLine) {
      this.connection.status("offline");
      return;
    }
    this.stream = new AbortController();
    this.heardAt = Date.now();
    this.connection.status("connecting");
    void this.run(this.stream.signal);
  };

  private expect() {
    this.heardAt = Date.now();
    clearTimeout(this.timer);
    this.timer = setTimeout(this.connect, silenceMs);
  }

  private async run(signal: AbortSignal) {
    let next: ReturnType<Connection["failed"]> = "retry";
    try {
      const done = await this.connection.read(signal, {
        expect: () => { if (!signal.aborted) this.expect(); },
        batch: () => {
          if (signal.aborted) return;
          this.expect();
          this.delay = firstDelayMs;
        },
      });
      if (done) next = "stop";
    } catch (error) {
      if (signal.aborted) return;
      next = this.connection.failed(error);
    }
    if (signal.aborted) return;
    clearTimeout(this.timer);
    this.stream = undefined;
    if (next === "stop") return;
    if (next === "restart") {
      this.connect();
      return;
    }
    this.connection.status("lost");
    this.timer = setTimeout(this.connect, this.delay);
    this.delay = Math.min(this.delay * 2, longestDelayMs);
  }
}
