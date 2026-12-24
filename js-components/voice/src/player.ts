import { OUTPUT_RATE, toFloats } from "./pcm.ts";

// Player plays the speech of one playback after another.
export interface Player {
  // Called with how many samples of a playback have been heard so far.
  onProgress: (playbackId: string, playedSamples: number) => void;
  play(playbackId: string, pcm: Uint8Array): void;
  // Silences a playback at once and forgets what is left of it.
  stop(playbackId: string): void;
  stopAll(): void;
  // Goes quiet at once and keeps what is still to be played, that which
  // arrives meanwhile too. Returns the playback that was being heard, which
  // can only be stopped now: part of a piece is gone.
  hold(): string | undefined;
  // Plays what was kept.
  resume(): void;
  // How long the device goes on with sound it already has.
  readonly lagMs: number;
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
  #held: { playbackId: string; buffer: AudioBuffer }[] | undefined;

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
    if (this.#held) this.#held.push({ playbackId, buffer });
    else this.#schedule(playbackId, buffer);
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

  get lagMs() {
    // Not every browser tells the latter.
    return ((this.#context.baseLatency || 0) + (this.#context.outputLatency || 0)) * 1000;
  }

  hold() {
    if (this.#held) return undefined;
    const now = this.#context.currentTime;
    // Between two pieces of a playback it is still that one's turn.
    const heard = this.#pieces.find(p => p.startsAt <= now)?.playbackId ?? this.#played.keys().next().value;
    this.#held = this.#keepOnly([]);
    return heard;
  }

  resume() {
    const held = this.#held ?? [];
    this.#held = undefined;
    this.#freeAt = 0;
    for (const { playbackId, buffer } of held) this.#schedule(playbackId, buffer);
  }

  // Silences all other pieces, and returns them.
  #keepOnly(kept: Piece[]) {
    const dropped = this.#pieces.filter(p => !kept.includes(p));
    this.#pieces = kept; // first, as a source that is stopped has "ended" too
    for (const { source } of dropped) {
      source.stop();
      source.disconnect();
    }
    return dropped;
  }

  stop(playbackId: string) {
    this.#held = this.#held?.filter(p => p.playbackId !== playbackId);
    const now = this.#context.currentTime;
    const kept = this.#pieces.filter(p => p.playbackId !== playbackId && p.startsAt <= now);
    const dropped = this.#keepOnly(kept);
    this.#played.delete(playbackId);
    this.#freeAt = Math.max(0, ...kept.map(p => p.startsAt + p.buffer.duration));
    // What was to follow moves up into the silence.
    for (const p of dropped) if (p.playbackId !== playbackId) this.#schedule(p.playbackId, p.buffer);
  }

  stopAll() {
    this.#held = undefined;
    for (const id of new Set(this.#pieces.map(p => p.playbackId))) this.stop(id);
    this.#played.clear();
  }
}
