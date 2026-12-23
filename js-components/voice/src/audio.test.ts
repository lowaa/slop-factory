import { afterEach, describe, expect, it, vi } from "vitest";
import { Microphone, microphoneProblem } from "./microphone.ts";
import { toBytes, toFloats } from "./pcm.ts";
import { WebAudioPlayer } from "./player.ts";
import { Resampler } from "./resampler.ts";

afterEach(() => vi.unstubAllGlobals());

describe("pcm", () => {
  it("survives the trip, from an odd offset too", () => {
    const bytes = toBytes(Int16Array.of(0, 0x4000, -0x8000));
    expect([...bytes]).toEqual([0, 0, 0, 0x40, 0, 0x80]);
    const shifted = new Uint8Array(7);
    shifted.set(bytes, 1);
    expect([...toFloats(shifted.subarray(1))]).toEqual([0, 0.5, -1]);
  });
});

const tone = (hz: number, rate: number) => Float32Array.from({ length: rate }, (_, i) => 0.5 * Math.sin(2 * Math.PI * hz * i / rate));
const inPieces = (r: Resampler, input: Float32Array, size: number) => {
  const out: number[] = [];
  for (let i = 0; i < input.length; i += size) out.push(...r.push(input.subarray(i, i + size)));
  return out;
};
const loudness = (s: number[]) => Math.sqrt(s.reduce((sum, v) => sum + v * v, 0) / s.length) / 0x7fff;

describe("Resampler", () => {
  it.each([48_000, 44_100, 16_000, 8000])("keeps a second's length and level from %i Hz", rate => {
    const out = inPieces(new Resampler(rate, 16_000), tone(440, rate), 1024);
    expect(Math.abs(out.length - 16_000)).toBeLessThan(80);
    expect(loudness(out.slice(200, -200))).toBeCloseTo(0.5 / Math.SQRT2, 2);
  });

  it("makes the same of a sound however it is cut up", () => {
    const input = tone(700, 44_100);
    const whole = inPieces(new Resampler(44_100, 16_000), input, input.length);
    const cut = inPieces(new Resampler(44_100, 16_000), input, 333);
    expect(cut).toEqual(whole);
  });

  it("removes what the lower rate can't carry", () => {
    const out = inPieces(new Resampler(48_000, 16_000), tone(11_000, 48_000), 1024);
    expect(loudness(out.slice(200))).toBeLessThan(0.002);
  });
});

describe("microphoneProblem", () => {
  it("names plain http before anything else", () => {
    vi.stubGlobal("isSecureContext", false);
    expect(microphoneProblem()).toBe("insecure");
  });

  it("says so in words when one is asked for", async () => {
    vi.stubGlobal("isSecureContext", false);
    await expect(Microphone.open({ onAudio: () => {} })).rejects.toMatchObject({ problem: "insecure", message: expect.stringContaining("https://") });
  });

  it.each([["NotAllowedError", "denied"], ["NotFoundError", "missing"], ["NotReadableError", "busy"]])("takes %s as %s", async (name, problem) => {
    vi.stubGlobal("isSecureContext", true);
    vi.stubGlobal("AudioWorkletNode", vi.fn());
    vi.stubGlobal("navigator", { mediaDevices: { getUserMedia: () => Promise.reject(new DOMException("", name)) } });
    await expect(Microphone.open({ onAudio: () => {} })).rejects.toMatchObject({ problem });
  });
});

// The clock and the sources of an AudioContext, moved by the test.
class FakeContext {
  currentTime = 0;
  destination = {};
  sources: FakeSource[] = [];

  createBuffer(_channels: number, length: number, rate: number) {
    return { length, duration: length / rate, copyToChannel: () => {} };
  }

  createBufferSource() {
    const source = new FakeSource();
    this.sources.push(source);
    return source;
  }

  advance(to: number) {
    this.currentTime = to;
    for (const s of this.sources) if (!s.stopped && !s.done && s.startsAt + s.buffer!.duration <= to) s.finish();
  }
}

class FakeSource extends EventTarget {
  buffer: { duration: number } | undefined;
  startsAt = -1;
  stopped = false;
  done = false;
  connect() {}
  disconnect() {}
  start(at: number) { this.startsAt = at; }
  stop() {
    this.stopped = true;
    this.finish(); // a real one also fires "ended"
  }
  finish() {
    this.done = true;
    this.dispatchEvent(new Event("ended"));
  }
}

const second = () => new Uint8Array(48_000);
const setup = () => {
  const context = new FakeContext();
  const player = new WebAudioPlayer(context as unknown as AudioContext);
  const progress: [string, number][] = [];
  player.onProgress = (id, n) => progress.push([id, n]);
  return { context, player, progress };
};

describe("WebAudioPlayer", () => {
  it("plays pieces back to back and counts what was heard", () => {
    const { context, player, progress } = setup();
    player.play("a", second());
    player.play("a", second());
    expect(context.sources[1].startsAt).toBeCloseTo(context.sources[0].startsAt + 1);
    context.advance(1.5);
    expect(progress).toEqual([["a", 24_000]]);
    context.advance(3);
    expect(progress).toEqual([["a", 24_000], ["a", 48_000]]);
  });

  it("stops one at once, counts none of it, and brings the next forward", () => {
    const { context, player, progress } = setup();
    player.play("a", second());
    player.play("a", second());
    player.play("b", second());
    context.advance(0.5);
    player.stop("a");
    expect(context.sources.slice(0, 3).every(s => s.stopped)).toBe(true);
    expect(context.sources[3].startsAt).toBeLessThan(0.6);
    context.advance(2);
    expect(progress).toEqual([["b", 24_000]]);
  });

  it("leaves what is being heard alone when a later one is stopped", () => {
    const { context, player, progress } = setup();
    player.play("a", second());
    player.play("b", second());
    context.advance(0.5);
    player.stop("b");
    context.advance(3);
    expect(progress).toEqual([["a", 24_000]]);
  });
});
