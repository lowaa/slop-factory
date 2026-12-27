import { expect, it } from "vitest";
import { OUTPUT_RATE, toFloats } from "./pcm.ts";
import { heardTone, lostTone } from "./tones.ts";

const loudest = (pcm: Uint8Array) => Math.max(...toFloats(pcm).map(Math.abs));

it("is heard more softly than the one for a loss, and too briefly to be taken for speech", () => {
  const samples = toFloats(heardTone());
  expect(samples.length / OUTPUT_RATE).toBeLessThan(0.1);
  expect(loudest(heardTone())).toBeLessThan(loudest(lostTone()));
  expect(loudest(heardTone())).toBeGreaterThan(0.05);
  // It neither begins nor ends with a click.
  expect([samples[0], samples.at(-1)].every(edge => Math.abs(edge!) < 0.001)).toBe(true);
});
