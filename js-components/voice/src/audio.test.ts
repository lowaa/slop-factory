import { afterEach, describe, expect, it, vi } from "vitest";
import { Microphone, microphoneProblem } from "./microphone.ts";
import { toBytes, toFloats } from "./pcm.ts";
import { WebAudioPlayer } from "./player.ts";
import { Resampler } from "./resampler.ts";

afterEach(() => vi.unstubAllGlobals());

// A second of which the first so many samples are silent.
const speech = (silent: number) => toBytes(new Int16Array(24_000).fill(3000, silent));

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
    let data = new Float32Array(length);
    return { length, duration: length / rate, copyToChannel: (samples: Float32Array<ArrayBuffer>) => { data = samples; }, getChannelData: () => data };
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
  const audible: [string, number][] = [];
  player.onProgress = (id, n) => progress.push([id, n]);
  player.onAudible = (id, agoMs) => audible.push([id, Math.round(agoMs)]);
  return { context, player, progress, audible };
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

  it("holds its sound at once, says whose it was, and plays the rest when resumed", () => {
    const { context, player, progress } = setup();
    player.play("a", second());
    player.play("b", second());
    context.advance(0.5);
    expect(player.hold()).toBe("a");
    expect(player.hold()).toBeUndefined();
    expect(context.sources.every(s => s.stopped)).toBe(true);
    player.stop("a");
    player.play("a2", second());
    context.advance(5);
    expect(progress).toEqual([]);
    expect(context.sources).toHaveLength(2);
    player.resume();
    expect(context.sources.slice(2).map(s => s.startsAt)).toEqual([5.03, 6.03]);
    context.advance(8);
    expect(progress).toEqual([["b", 24_000], ["a2", 24_000]]);
  });

  it("takes a gap in a playback for part of it, and one not begun for nothing heard", () => {
    const { context, player } = setup();
    player.play("a", second());
    expect(player.hold()).toBeUndefined();
    player.resume();
    context.advance(2);
    expect(player.hold()).toBe("a");
    player.stopAll();
    player.play("b", second());
    expect(context.sources).toHaveLength(3);
    expect(player.hold()).toBeUndefined();
  });

  it("plays a cue at once, with what follows after it, and tells nothing of it", () => {
    const { context, player, progress, audible } = setup();
    player.cue(speech(0));
    player.play("a", second());
    expect(context.sources.map(s => s.startsAt)).toEqual([0.03, 1.03]);
    context.advance(1.5);
    expect(progress).toEqual([]);
    expect(audible).toEqual([]);
    expect(player.hold()).toBe("a");
  });

  it("doesn't play a cue again after a hold, nor over or between what is said", () => {
    const { context, player } = setup();
    player.cue(second());
    context.advance(0.5);
    expect(player.hold()).toBeUndefined();
    expect(context.sources[0].stopped).toBe(true);
    player.cue(second());
    player.resume();
    expect(context.sources).toHaveLength(1);
    player.play("a", second());
    expect(context.sources[1].startsAt).toBeCloseTo(0.53);
    player.cue(second());
    expect(context.sources).toHaveLength(2);
  });

  it("keeps what is said after a cue behind it when another is stopped", () => {
    const { context, player } = setup();
    player.cue(second());
    player.play("a", second());
    player.play("b", second());
    player.stop("a");
    expect(context.sources.at(-1)!.startsAt).toBeCloseTo(1.03);
    player.stopAll();
    expect(context.sources.every(s => s.stopped)).toBe(true);
  });

  it("tells once when a playback was first heard, without its silence", () => {
    const { context, player, audible } = setup();
    Object.assign(context, { outputLatency: 0.2 });
    player.play("a", second());
    player.play("a", speech(12_000));
    player.play("a", speech(0));
    context.advance(1.1);
    expect(audible).toEqual([]);
    context.advance(2.1); // it was heard at 0.03 + 1.5 + 0.2
    expect(audible).toEqual([["a", 370]]);
    context.advance(5);
    expect(audible).toHaveLength(1);
  });

  it("tells it of one that is cut short, if it had begun", () => {
    const { context, player, audible } = setup();
    player.play("a", speech(12_000));
    player.play("b", speech(0));
    context.advance(0.4);
    player.hold();
    expect(audible).toEqual([]);
    player.resume();
    context.advance(1); // it began again at 0.43
    player.hold();
    expect(audible).toEqual([["a", 70]]);
  });

  it("tells it of one that is stopped while it sounds", () => {
    const { context, player, audible } = setup();
    player.play("a", speech(12_000));
    context.advance(0.63);
    player.stop("a");
    expect(audible).toEqual([["a", 100]]);
    player.play("a", speech(0));
    context.advance(3);
    expect(audible).toHaveLength(2);
  });

  it("says how far behind the device is, as far as the browser knows", () => {
    const { context, player } = setup();
    expect(player.lagMs).toBe(0);
    Object.assign(context, { baseLatency: 0.01 });
    expect(player.knownLagMs).toBeUndefined();
    Object.assign(context, { outputLatency: 0.03 });
    expect(player.lagMs).toBeCloseTo(40);
    expect(player.knownLagMs).toBeCloseTo(40);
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
