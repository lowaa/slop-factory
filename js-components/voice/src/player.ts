import { OUTPUT_RATE, toFloats } from "./pcm.ts";

// Player plays the speech of one playback after another.
export interface Player {
  // Called with how many samples of a playback have been heard so far.
  onProgress: (playbackId: string, playedSamples: number) => void;
  play(playbackId: string, pcm: Uint8Array): void;
  // Silences a playback at once and forgets what is left of it.
  stop(playbackId: string): void;
  stopAll(): void;
}

type Piece = { playbackId: string; buffer: AudioBuffer; source: AudioBufferSourceNode; startsAt: number };

// A little time to hand the first piece over, so that it isn't clipped.
const LEAD_SECONDS = 0.03;

export class WebAudioPlayer implements Player {
  onProgress: Player["onProgress"] = () => {};
  readonly #context: AudioContext;
  #pieces: Piece[] = [];
  readonly #played = new Map<string, number>();
  #freeAt = 0;

  constructor(context = new AudioContext({ sampleRate: OUTPUT_RATE })) {
    this.#context = context;
  }

  // Browsers allow sound only after a tap: call it from the handler of one.
  unlock(): Promise<void> {
    return this.#context.resume();
  }

  async close() {
    this.stopAll();
    await this.#context.close();
  }

  play(playbackId: string, pcm: Uint8Array) {
    const samples = toFloats(pcm);
    if (!samples.length) return;
    const buffer = this.#context.createBuffer(1, samples.length, OUTPUT_RATE);
    buffer.copyToChannel(samples, 0);
    this.#schedule(playbackId, buffer);
  }

  #schedule(playbackId: string, buffer: AudioBuffer) {
    const source = this.#context.createBufferSource();
    source.buffer = buffer;
    source.connect(this.#context.destination);
    const startsAt = Math.max(this.#freeAt, this.#context.currentTime + LEAD_SECONDS);
    const piece = { playbackId, buffer, source, startsAt };
    source.addEventListener("ended", () => this.#heard(piece));
    source.start(startsAt);
    this.#freeAt = startsAt + buffer.duration;
    this.#pieces.push(piece);
  }

  #heard(piece: Piece) {
    if (!this.#pieces.includes(piece)) return; // silenced
    this.#pieces = this.#pieces.filter(p => p !== piece);
    const played = (this.#played.get(piece.playbackId) ?? 0) + piece.buffer.length;
    this.#played.set(piece.playbackId, played);
    this.onProgress(piece.playbackId, played);
  }

  stop(playbackId: string) {
    const now = this.#context.currentTime;
    const kept = this.#pieces.filter(p => p.playbackId !== playbackId && p.startsAt <= now);
    const dropped = this.#pieces.filter(p => !kept.includes(p));
    this.#pieces = kept; // first, as a source that is stopped has "ended" too
    for (const { source } of dropped) {
      source.stop();
      source.disconnect();
    }
    this.#played.delete(playbackId);
    this.#freeAt = Math.max(0, ...kept.map(p => p.startsAt + p.buffer.duration));
    // What was to follow moves up into the silence.
    for (const p of dropped) if (p.playbackId !== playbackId) this.#schedule(p.playbackId, p.buffer);
  }

  stopAll() {
    for (const id of new Set(this.#pieces.map(p => p.playbackId))) this.stop(id);
    this.#played.clear();
  }
}
