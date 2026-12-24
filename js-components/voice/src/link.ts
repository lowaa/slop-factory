import { INPUT_RATE } from "./pcm.ts";
import {
  type ClientMessage,
  type Mode,
  type OpenReason,
  type ServerMessage,
  StreamError,
  type VoiceStream,
  type VoiceTransport,
} from "./transport.ts";

const OPEN_MS = 10_000;
// How many of the server's heartbeats may go missing.
const MISSED_BEATS = 4;
// How much speech may wait here for the server. A page that froze hands over
// all it missed at once, so being behind for a moment isn't a slow connection.
const MAX_WAITING_SAMPLES = 10 * INPUT_RATE;
// How far back it is known when a sound was heard: more than the pause that
// ends an utterance, and what the server takes to tell.
const REMEMBERED_SAMPLES = 60 * INPUT_RATE;

type Ready = Extract<ServerMessage, { kind: "ready" }>;

type Input = Extract<ClientMessage, { kind: "input_audio" | "end_of_input" | "discard_input" }>;

const samplesOf = (input: Input) => input.kind === "input_audio" ? input.pcm.byteLength / 2 : 0;

type Options = {
  transport: VoiceTransport;
  mode: Mode;
  reason: OpenReason;
  onReady: (link: Link, ready: Ready) => void;
  onMessage: (link: Link, message: ServerMessage) => void;
  // Called once, unless the link is finished or closed first.
  onEnd: (link: Link, error: StreamError) => void;
};

// Link is one stream, kept alive and watched for silence and for falling
// behind. The session above it moves from one to the next.
export class Link {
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
  // Input that the server has no room for yet, in order.
  #waiting: Input[] = [];
  #waitingSamples = 0;
  #given = 0;
  // Where each piece of the input ended, and when it was given.
  #times: { end: number; at: number }[] = [];

  constructor(options: Options) {
    this.#options = options;
    this.#silence = this.#expectWithin(OPEN_MS);
    this.#stream = options.transport.open({ mode: options.mode, reason: options.reason, signal: this.#abort.signal });
    void this.#read();
  }

  get isReady() {
    return this.#ready !== undefined && !this.#done;
  }

  send(message: ClientMessage) {
    if (!this.#done) this.#stream.send(message);
  }

  // sendInput keeps to what the server allows to be unconfirmed: the rest
  // waits, and what ends an utterance waits behind it.
  sendInput(input: Input) {
    if (this.#done) return;
    this.#remember(samplesOf(input));
    this.#waiting.push(input);
    this.#waitingSamples += samplesOf(input);
    this.#sendWaiting();
    if (this.#waitingSamples > MAX_WAITING_SAMPLES) this.#end(new StreamError("failed", "The connection is too slow for voice."));
  }

  #remember(samples: number) {
    if (!samples) return;
    this.#given += samples;
    this.#times.push({ end: this.#given, at: performance.now() });
    while (this.#times[0].end < this.#given - REMEMBERED_SAMPLES) this.#times.shift();
  }

  // capturedAt is when the microphone heard the input's nth sample, by
  // performance.now(), or undefined if that is too long ago to tell.
  capturedAt(sample: number): number | undefined {
    const piece = this.#times.find(({ end }) => end > sample);
    if (!piece || (piece === this.#times[0] && this.#given > REMEMBERED_SAMPLES)) return undefined;
    return piece.at - (piece.end - sample) * 1000 / INPUT_RATE;
  }

  get takesTimings() {
    return this.isReady && this.#ready!.takesTimings;
  }

  #sendWaiting() {
    const allowed = (this.#ready?.maxUnconfirmedInputMs ?? 0) * INPUT_RATE / 1000;
    let next = this.#waiting[0];
    while (next) {
      const samples = samplesOf(next);
      const room = Math.max(0, Math.floor(allowed - (this.#sent - this.#confirmed)));
      if (next.kind === "input_audio" && samples > room) {
        // Split, as one piece may be more than is ever allowed.
        if (room) this.#sendNow({ kind: "input_audio", pcm: next.pcm.slice(0, room * 2) });
        this.#waiting[0] = { kind: "input_audio", pcm: next.pcm.slice(room * 2) };
        return;
      }
      this.#waiting.shift();
      this.#sendNow(next);
      next = this.#waiting[0];
    }
  }

  #sendNow(input: Input) {
    this.#waitingSamples -= samplesOf(input);
    this.#sent += samplesOf(input);
    this.send(input);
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
        this.#sendWaiting();
        break;
      default:
        this.#options.onMessage(this, message);
    }
  }
}
