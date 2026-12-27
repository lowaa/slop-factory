import type { Player } from "./player.ts";
import { PushQueue } from "./push_queue.ts";
import {
  type Choices,
  type ClientMessage,
  type Mode,
  type OpenReason,
  type Opening,
  type Readiness,
  type ServerMessage,
  StreamError,
  type VoiceStream,
  type VoiceTransport,
} from "./transport.ts";

export const RENEW_MS = 15_000; // before a silence would end the stream

// TestStream is a stream whose server end is the test.
export class TestStream implements VoiceStream {
  readonly mode: Mode;
  readonly reason: OpenReason;
  readonly signal: AbortSignal;
  readonly sent: ClientMessage[] = [];
  finished = false;
  takesTimings = true;
  readonly #incoming = new PushQueue<ServerMessage | StreamError>();

  constructor(mode: Mode, reason: OpenReason, signal: AbortSignal) {
    this.mode = mode;
    this.reason = reason;
    this.signal = signal;
  }

  send(message: ClientMessage) {
    this.sent.push(message);
  }

  finish() {
    this.finished = true;
  }

  get messages() {
    const incoming = this.#incoming;
    return (async function* () {
      for await (const m of incoming) {
        if (m instanceof StreamError) throw m;
        yield m;
      }
    })();
  }

  // receive is told once the session has taken the messages in.
  async receive(...messages: (ServerMessage | StreamError)[]) {
    for (const m of messages) this.#incoming.push(m);
    for (let i = 0; i < 20 * messages.length; i++) await Promise.resolve(); // oxlint-disable-line no-await-in-loop -- one microtask at a time
  }

  ready(renewAfterMs = RENEW_MS) {
    return this.receive({ kind: "ready", heartbeatMs: 5000, renewAfterMs, maxUnconfirmedInputMs: 2000, takesTimings: this.takesTimings });
  }

  kinds() {
    return this.sent.map(m => m.kind);
  }
}

export class TestTransport implements VoiceTransport {
  readonly streams: TestStream[] = [];

  open({ mode, reason, signal }: { mode: Mode; reason: OpenReason; signal: AbortSignal }) {
    const stream = new TestStream(mode, reason, signal);
    this.streams.push(stream);
    return stream;
  }

  choices(): Promise<Choices> {
    return Promise.resolve({ choices: [], defaults: { options: {} } });
  }

  suggestNames(_opening: Opening, _signal?: AbortSignal): Promise<string[]> {
    return Promise.resolve([]);
  }

  readiness(): Promise<Readiness> {
    return Promise.resolve({ status: "ready", handsFree: true });
  }
}

// TestPlayer is heard when the test says so.
export class TestPlayer implements Player {
  onProgress: Player["onProgress"] = () => {};
  onAudible: Player["onAudible"] = () => {};
  readonly log: string[] = [];
  readonly lagMs = 40;
  readonly knownLagMs = 40;
  // What is being heard, as the test says.
  heard: string | undefined;

  hold() {
    this.log.push("hold");
    return this.heard;
  }

  resume() {
    this.log.push("resume");
  }

  play(playbackId: string, pcm: Uint8Array) {
    this.log.push(`play ${playbackId} ${pcm.byteLength / 2}`);
  }

  cue() {
    this.log.push("cue");
  }

  stop(playbackId: string) {
    this.log.push(`stop ${playbackId}`);
  }

  stopAll() {
    this.log.push("stop all");
  }
}
