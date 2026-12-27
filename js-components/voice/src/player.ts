import { OUTPUT_RATE, toFloats } from "./pcm.ts";

// Player plays the speech of one playback after another.
export interface Player {
  // Called with how many samples of a playback have been heard so far.
  onProgress: (playbackId: string, playedSamples: number) => void;
  // Called once for a playback, with how long ago the user began to hear it:
  // not its silence, nor what the device was yet to play.
  onAudible: (playbackId: string, agoMs: number) => void;
  play(playbackId: string, pcm: Uint8Array): void;
  // Plays a short sound that is no playback: nothing is told of it, and it is
  // dropped where it would wait or be in the way. What is played next follows it.
  cue(pcm: Uint8Array): void;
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
  // The same, or undefined if the browser doesn't tell.
  readonly knownLagMs: number | undefined;
}

type Piece = { playbackId: string; buffer: AudioBuffer; source: AudioBufferSourceNode; startsAt: number; audibleAt: number | undefined };

// A little time to hand the first piece over, so that it isn't clipped.
const LEAD_SECONDS = 0.03;
// Quieter than this, a synthesiser's lead-in isn't speech yet: -50 dB.
const AUDIBLE = 0.003;

export class WebAudioPlayer implements Player {
  onProgress: Player["onProgress"] = () => {};
  onAudible: Player["onAudible"] = () => {};
  readonly #context: AudioContext;
  #pieces: Piece[] = [];
  readonly #played = new Map<string, number>();
  // The playbacks whose beginning has been told.
  readonly #told = new Set<string>();
  #freeAt = 0;
  #held: { playbackId: string; buffer: AudioBuffer }[] | undefined;
  #cue: { source: AudioBufferSourceNode; endsAt: number } | undefined;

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
    const buffer = this.#bufferOf(pcm);
    if (!buffer) return;
    if (this.#held) this.#held.push({ playbackId, buffer });
    else this.#schedule(playbackId, buffer);
  }

  cue(pcm: Uint8Array) {
    const buffer = this.#bufferOf(pcm);
    if (!buffer || this.#held || this.#pieces.length) return;
    this.#dropCue();
    const source = this.#sourceOf(buffer);
    const startsAt = this.#context.currentTime + LEAD_SECONDS;
    source.start(startsAt);
    this.#cue = { source, endsAt: startsAt + buffer.duration };
  }

  #dropCue() {
    this.#cue?.source.stop();
    this.#cue?.source.disconnect();
    this.#cue = undefined;
  }

  #bufferOf(pcm: Uint8Array) {
    const samples = toFloats(pcm);
    if (!samples.length) return undefined;
    const buffer = this.#context.createBuffer(1, samples.length, OUTPUT_RATE);
    buffer.copyToChannel(samples, 0);
    return buffer;
  }

  #sourceOf(buffer: AudioBuffer) {
    const source = this.#context.createBufferSource();
    source.buffer = buffer;
    source.connect(this.#context.destination);
    return source;
  }

  #schedule(playbackId: string, buffer: AudioBuffer) {
    const source = this.#sourceOf(buffer);
    const startsAt = Math.max(this.#freeAt, this.#cue?.endsAt ?? 0, this.#context.currentTime + LEAD_SECONDS);
    const quiet = buffer.getChannelData(0).findIndex(sample => Math.abs(sample) >= AUDIBLE);
    const audibleAt = quiet < 0 ? undefined : startsAt + quiet / OUTPUT_RATE;
    const piece = { playbackId, buffer, source, startsAt, audibleAt };
    source.addEventListener("ended", () => this.#heard(piece));
    source.start(startsAt);
    this.#freeAt = startsAt + buffer.duration;
    this.#pieces.push(piece);
  }

  #heard(piece: Piece) {
    if (!this.#pieces.includes(piece)) return; // silenced
    this.#tell(piece);
    this.#pieces = this.#pieces.filter(p => p !== piece);
    const played = (this.#played.get(piece.playbackId) ?? 0) + piece.buffer.length;
    this.#played.set(piece.playbackId, played);
    this.onProgress(piece.playbackId, played);
  }

  // tell needs no timer: the end of a piece is soon enough, as it says how
  // long ago the beginning was.
  #tell({ playbackId, audibleAt }: Piece) {
    if (audibleAt === undefined || this.#told.has(playbackId)) return;
    this.#told.add(playbackId);
    this.onAudible(playbackId, (this.#context.currentTime - audibleAt) * 1000 - this.lagMs);
  }

  // Before a piece is cut short.
  #tellBegun() {
    const now = this.#context.currentTime - this.lagMs / 1000;
    for (const piece of this.#pieces) if (piece.audibleAt !== undefined && piece.audibleAt <= now) this.#tell(piece);
  }

  get lagMs() {
    // Not every browser tells the latter.
    return ((this.#context.baseLatency || 0) + (this.#context.outputLatency || 0)) * 1000;
  }

  get knownLagMs() {
    return this.#context.outputLatency ? this.lagMs : undefined;
  }

  hold() {
    if (this.#held) return undefined;
    this.#dropCue();
    this.#tellBegun();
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
    this.#tellBegun();
    this.#held = this.#held?.filter(p => p.playbackId !== playbackId);
    const now = this.#context.currentTime;
    const kept = this.#pieces.filter(p => p.playbackId !== playbackId && p.startsAt <= now);
    const dropped = this.#keepOnly(kept);
    this.#played.delete(playbackId);
    this.#told.delete(playbackId);
    this.#freeAt = Math.max(0, ...kept.map(p => p.startsAt + p.buffer.duration));
    // What was to follow moves up into the silence.
    for (const p of dropped) if (p.playbackId !== playbackId) this.#schedule(p.playbackId, p.buffer);
  }

  stopAll() {
    this.#dropCue();
    this.#held = undefined;
    for (const id of new Set(this.#pieces.map(p => p.playbackId))) this.stop(id);
    this.#played.clear();
    this.#told.clear();
  }
}
