// Runs on the browser's audio thread, which loads it as it is: plain
// JavaScript with no imports.
const SIZE = 1024;

class Capture extends AudioWorkletProcessor {
  #batch = new Float32Array(SIZE);
  #filled = 0;

  constructor() {
    super();
    // Any message asks for what it has so far. null says that this was all.
    this.port.addEventListener("message", () => {
      const rest = this.#batch.slice(0, this.#filled);
      this.#filled = 0;
      this.port.postMessage(rest, [rest.buffer]);
      this.port.postMessage(null, []);
    });
    this.port.start();
  }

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
