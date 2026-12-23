// Runs on the browser's audio thread, which loads it as it is: plain
// JavaScript with no imports.
const SIZE = 1024;

class Capture extends AudioWorkletProcessor {
  #batch = new Float32Array(SIZE);
  #filled = 0;

  process([input]) {
    const channel = input[0];
    if (!channel) return true; // nothing is connected yet
    this.#batch.set(channel, this.#filled);
    this.#filled += channel.length;
    if (this.#filled >= SIZE) {
      this.port.postMessage(this.#batch, [this.#batch.buffer]);
      this.#batch = new Float32Array(SIZE);
      this.#filled = 0;
    }
    return true;
  }
}

registerProcessor("slop-voice-capture", Capture);
