import { OUTPUT_RATE, toBytes } from "./pcm.ts";

// Tones are made here, as the server that speaks may be what is gone, and so
// that they sound at once.
interface Notes {
  hertz: number[];
  noteSeconds: number;
  fadeSeconds: number;
  loudness: number;
}

function tone({ hertz, noteSeconds, fadeSeconds, loudness }: Notes): Uint8Array {
  const length = Math.round(noteSeconds * OUTPUT_RATE);
  const samples = new Int16Array(length * hertz.length);
  for (const [note, pitch] of hertz.entries()) {
    for (let i = 0; i < length; i++) {
      const edge = Math.min(i, length - 1 - i) / OUTPUT_RATE;
      const volume = loudness * Math.min(1, edge / fadeSeconds);
      samples[note * length + i] = Math.round(Math.sin(2 * Math.PI * pitch * i / OUTPUT_RATE) * volume * 0x7fff);
    }
  }
  return toBytes(samples);
}

// Two falling notes, for someone who talks without looking at the screen.
export const lostTone = () => tone({ hertz: [523, 349], noteSeconds: 0.18, fadeSeconds: 0.02, loudness: 0.2 });

// Two rising notes, soft, to say that what the user said was heard and sent.
// Together they are shorter than the least that Slop Voice takes for speech.
export const heardTone = () => tone({ hertz: [660, 880], noteSeconds: 0.045, fadeSeconds: 0.012, loudness: 0.1 });
