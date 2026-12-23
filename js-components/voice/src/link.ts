import { INPUT_RATE } from "./pcm.ts";
import {
  type ClientMessage,
  type OpenReason,
  type ServerMessage,
  StreamError,
  type VoiceStream,
  type VoiceTransport,
} from "./transport.ts";

const OPEN_MS = 10_000;
// How many of the server's heartbeats may go missing.
const MISSED_BEATS = 4;

type Ready = Extract<ServerMessage, { kind: "ready" }>;

type Options = {
  transport: VoiceTransport;
  reason: OpenReason;
  onReady: (link: Link, ready: Ready) => void;
  onMessage: (link: Link, message: ServerMessage) => void;
  // Called once, unless the link is finished or closed first.
  onEnd: (link: Link, error: StreamError) => void;
};

// Link is one stream, kept alive and watched for silence and for falling
// behind. The session above it moves from one to the next.
export class Link {
  // Utterances the session had begun before this stream's first.
  // Utterances the session had begun before it moved here.
  before = 0;
  renewAfterMs = 0;
  readonly #options: Options;
  readonly #abort = new AbortController();
  readonly #stream: VoiceStream;
  #ready: Ready | undefined;
  #done = false;
  #silence: ReturnType<typeof setTimeout>;
  #sent = 0;
  #confirmed = 0;

  constructor(options: Options) {
    this.#options = options;
    this.#silence = this.#expectWithin(OPEN_MS);
    this.#stream = options.transport.open({ reason: options.reason, signal: this.#abort.signal });
    void this.#read();
  }

  get isReady() {
    return this.#ready !== undefined && !this.#done;
  }

  send(message: ClientMessage) {
    if (!this.#done) this.#stream.send(message);
  }

  sendAudio(pcm: Uint8Array<ArrayBuffer>) {
    this.#sent += pcm.byteLength / 2;
    this.send({ kind: "input_audio", pcm });
    const allowed = (this.#ready?.maxUnconfirmedInputMs ?? 0) * INPUT_RATE / 1000;
    if (this.#sent - this.#confirmed > allowed) this.#end(new StreamError("failed", "The connection is too slow for voice."));
  }

  // Leaves the stream in order, once nothing more is wanted from it.
  finish() {
    if (this.#done) return;
    this.#done = true;
    clearTimeout(this.#silence);
    this.#stream.finish();
  }

  // Drops the stream and whatever is on its way.
  close() {
    this.#done = true;
    clearTimeout(this.#silence);
    this.#abort.abort();
  }

  #end(error: StreamError) {
    if (this.#done) return;
    this.close();
    this.#options.onEnd(this, error);
  }

  #expectWithin(ms: number) {
    return setTimeout(() => this.#end(new StreamError("lost", "The voice server has gone silent.")), ms);
  }

  async #read() {
    try {
      for await (const message of this.#stream.messages) {
        if (this.#done) return;
        this.#take(message);
      }
      this.#end(new StreamError("lost", "The voice server ended the stream."));
    } catch (err) {
      this.#end(err instanceof StreamError ? err : new StreamError("failed", "The voice stream failed."));
    }
  }

  #take(message: ServerMessage) {
    if (message.kind === "ready") this.#ready = message;
    clearTimeout(this.#silence);
    this.#silence = this.#expectWithin(this.#ready ? this.#ready.heartbeatMs * MISSED_BEATS : OPEN_MS);
    switch (message.kind) {
      case "ready":
        this.#options.onReady(this, message);
        break;
      case "heartbeat":
        // Answering needs no timer, which a browser slows in a hidden page.
        this.send(message);
        break;
      case "input_progress":
        this.#confirmed = message.receivedSamples;
        break;
      default:
        this.#options.onMessage(this, message);
    }
  }
}
