import { OUTPUT_RATE, toBytes } from "./pcm.ts";

const NOTE_SECONDS = 0.18;
const FADE_SECONDS = 0.02;
const LOUDNESS = 0.2;

// Two falling notes, for someone who talks without looking at the screen.
// They are made here, as the server that speaks may be what is gone.
export function lostTone(): Uint8Array {
  const length = Math.round(NOTE_SECONDS * OUTPUT_RATE);
  const samples = new Int16Array(length * 2);
  for (const [note, hertz] of [523, 349].entries()) {
    for (let i = 0; i < length; i++) {
      const edge = Math.min(i, length - 1 - i) / OUTPUT_RATE;
      const volume = LOUDNESS * Math.min(1, edge / FADE_SECONDS);
      samples[note * length + i] = Math.round(Math.sin(2 * Math.PI * hertz * i / OUTPUT_RATE) * volume * 0x7fff);
    }
  }
  return toBytes(samples);
}
