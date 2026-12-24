import { INPUT_RATE } from "./pcm.ts";

// Often enough to look alive, without redrawing for every piece of audio.
const WINDOW_SAMPLES = INPUT_RATE / 20;
// Speech is quiet beside a sample's range: its loudest part is about 60 dB
// above a silent room.
const RANGE_DB = 60;

// LevelMeter turns what a microphone hears into how loud it looks, from 0 to 1.
export class LevelMeter {
  readonly #onLevel: (level: number) => void;
  #sum = 0;
  #count = 0;

  constructor(onLevel: (level: number) => void) {
    this.#onLevel = onLevel;
  }

  add(samples: Int16Array) {
    for (const sample of samples) {
      this.#sum += (sample / 0x80_00) ** 2;
      if (++this.#count < WINDOW_SAMPLES) continue;
      const db = 10 * Math.log10(this.#sum / this.#count);
      this.#onLevel(Math.min(1, Math.max(0, 1 + db / RANGE_DB)));
      this.reset();
    }
  }

  reset() {
    this.#sum = this.#count = 0;
  }
}
