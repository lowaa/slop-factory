import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Microphone } from "./microphone.ts";
// The audio thread's own code, which the browser loads by its URL.
import "./capture_worklet.js"; // oxlint-disable-line import/no-unassigned-import -- it only registers itself

type Listener = (event: { data: unknown }) => void;
type Processor = { port: FakePort; process: (inputs: Float32Array[][]) => boolean };

const thread = vi.hoisted(() => {
  const found: { Capture?: new () => unknown; port?: unknown } = {};
  vi.stubGlobal("AudioWorkletProcessor", class { port = found.port; });
  vi.stubGlobal("registerProcessor", (_name: string, Capture: new () => unknown) => { found.Capture = Capture; });
  return found;
});

// One end of a channel, whose messages wait until the test delivers them.
class FakePort {
  other!: FakePort;
  readonly #waiting: unknown[] = [];
  readonly #listeners: Listener[] = [];

  addEventListener(_type: string, listener: Listener) { this.#listeners.push(listener); }
  start() {}
  postMessage(data: unknown) { this.other.#waiting.push(structuredClone(data)); }

  deliver() {
    for (const data of this.#waiting.splice(0)) for (const listener of this.#listeners) listener({ data });
  }
}

class FakeTrack extends EventTarget {
  live = true;
  stop() { this.live = false; }
}

const QUANTUM = 128; // what a browser gives the audio thread at a time
const page = new FakePort();
let track: FakeTrack;
let processor: Processor;
let closed: boolean;

beforeEach(() => {
  vi.useFakeTimers();
  track = new FakeTrack();
  closed = false;
  const audio = page.other = new FakePort();
  audio.other = page;
  vi.stubGlobal("isSecureContext", true);
  vi.stubGlobal("navigator", { mediaDevices: { getUserMedia: () => Promise.resolve({ get active() { return track.live; }, getTracks: () => [track], getAudioTracks: () => [track] }) } });
  vi.stubGlobal("AudioContext", class {
    sampleRate = 16_000;
    audioWorklet = { addModule: () => Promise.resolve() };
    get state() { return closed ? "closed" : "running"; }
    createMediaStreamSource() { return { connect() {} }; }
    resume() { return Promise.resolve(); }
    close() { closed = true; return Promise.resolve(); }
  });
  vi.stubGlobal("AudioWorkletNode", class {
    port = page;
    constructor() {
      thread.port = audio;
      processor = new thread.Capture!() as Processor;
    }
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const hears = (quanta: number) => { for (let i = 0; i < quanta; i++) processor.process([[new Float32Array(QUANTUM).fill(0.5)]]); };

const open = async () => {
  const heard: number[] = [];
  const mic = await Microphone.open({ onAudio: samples => heard.push(samples.length) });
  return { mic, total: () => heard.reduce((sum, n) => sum + n, 0) };
};

describe("finish", () => {
  it("gives all that was heard before it, and then lets go", async () => {
    const { mic, total } = await open();
    hears(20); // two batches that the page hasn't got to, and half of another
    const finished = mic.finish();
    expect(total()).toBe(0);
    expect(track.live).toBe(true);
    page.other.deliver();
    page.deliver();
    await finished;
    // The resampler keeps the last millisecond, to see what comes after it.
    expect(total()).toBeGreaterThan(20 * QUANTUM - 32);
    expect(track.live).toBe(false);
    expect(closed).toBe(true);
  });

  it("doesn't wait for an audio thread that has stopped", async () => {
    const { mic } = await open();
    const finished = mic.finish();
    await vi.runAllTimersAsync();
    await finished;
    expect(track.live).toBe(false);
  });

  it("is over when the microphone is taken away", async () => {
    const { mic } = await open();
    const finished = mic.finish();
    track.dispatchEvent(new Event("ended"));
    await finished;
    expect(closed).toBe(true);
    expect(vi.getTimerCount()).toBe(0);
  });
});
