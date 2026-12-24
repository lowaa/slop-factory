import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { lostTone } from "./lost_tone.ts";
import { OUTPUT_RATE, toFloats } from "./pcm.ts";
import { ReadinessWatch } from "./readiness_watch.ts";
import { Redialer } from "./redialer.ts";
import type { Readiness } from "./transport.ts";

const ready: Readiness = { status: "ready", handsFree: true };
let answer: Readiness;
const dial = vi.fn();
// What else the page needs of voice.
let wanted: boolean;
let readiness: ReadinessWatch;
let redialer: Redialer;

function visible(state: "visible" | "hidden") {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
}

const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);

beforeEach(async () => {
  vi.useFakeTimers();
  vi.spyOn(Math, "random").mockReturnValue(0); // the longest of each wait
  visible("visible");
  answer = ready;
  wanted = true;
  dial.mockReset();
  dial.mockImplementation(() => redialer.dialled());
  readiness = new ReadinessWatch({ readiness: () => Promise.resolve(answer) });
  redialer = new Redialer({ readiness, ready: () => wanted && readiness.snapshot()?.status === "ready", dial });
  redialer.start();
  await pass(0);
});
afterEach(() => {
  redialer.stop();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

// How long after each loss it dialled again.
async function waits(losses: number) {
  const all = [];
  for (let i = 0; i < losses; i++) {
    dial.mockClear();
    redialer.lost(false);
    let ms = 0;
    for (; !dial.mock.calls.length && ms < 60_000; ms += 500) await pass(500); // oxlint-disable-line no-await-in-loop -- time goes by
    all.push(ms);
  }
  return all;
}

it("connects once voice is ready, and not again while connected", async () => {
  expect(dial.mock.calls).toEqual([["first"]]);
  redialer.opened();
  globalThis.dispatchEvent(new Event("focus"));
  await pass(60_000);
  expect(dial).toHaveBeenCalledTimes(1);
});

it("waits longer after each loss, up to half a minute", async () => {
  expect(await waits(8)).toEqual([500, 1000, 2000, 4000, 8000, 16_000, 30_000, 30_000]);
  expect(dial).toHaveBeenLastCalledWith("recovery");
});

it("starts over once a connection has held, and not before", async () => {
  await waits(4);
  redialer.opened();
  await pass(9_999);
  expect(await waits(1)).toEqual([8000]);
  redialer.opened();
  await pass(10_000);
  expect(await waits(1)).toEqual([500]);
});

it("connects when told that it may, but no sooner than it would have", async () => {
  dial.mockClear();
  wanted = false;
  redialer.lost(false);
  wanted = true;
  redialer.check();
  expect(dial).not.toHaveBeenCalled();
  wanted = false;
  await pass(1_000);
  expect(dial).not.toHaveBeenCalled();
  wanted = true;
  redialer.check();
  expect(dial.mock.calls).toEqual([["recovery"]]);
});

it("skips the short waits after a failure", async () => {
  dial.mockClear();
  redialer.lost(true);
  await pass(4_999);
  expect(dial).not.toHaveBeenCalled();
  await pass(1);
  expect(dial).toHaveBeenCalledTimes(1);
});

it("waits for voice to be ready, not only for the time to pass", async () => {
  dial.mockClear();
  answer = { status: "not_ready", components: [] };
  redialer.lost(false);
  await pass(20_000);
  expect(dial).not.toHaveBeenCalled();
  answer = ready;
  await pass(5_000);
  expect(dial.mock.calls).toEqual([["recovery"]]);
});

it.each(["focus", "online", "pageshow"])("doesn't wait when there is a %s", async event => {
  await waits(6);
  dial.mockClear();
  redialer.lost(false);
  await pass(0);
  expect(dial).not.toHaveBeenCalled();
  globalThis.dispatchEvent(new Event(event));
  await pass(0);
  expect(dial).toHaveBeenCalledTimes(1);
});

it("leaves a hidden page alone until it is shown", async () => {
  dial.mockClear();
  visible("hidden");
  redialer.lost(false);
  await pass(60_000);
  globalThis.dispatchEvent(new Event("online"));
  await pass(0);
  expect(dial).not.toHaveBeenCalled();
  visible("visible");
  document.dispatchEvent(new Event("visibilitychange"));
  await pass(0);
  expect(dial.mock.calls).toEqual([["recovery"]]);
});

it("leaves a page alone that is hidden by the time voice is ready", async () => {
  dial.mockClear();
  answer = { status: "not_ready", components: [] };
  redialer.lost(false);
  await pass(1_000);
  answer = ready;
  visible("hidden");
  readiness.recheck();
  await pass(0);
  expect(readiness.snapshot()).toEqual(ready);
  expect(dial).not.toHaveBeenCalled();
});

it("does nothing for a connection that someone else has opened, or once stopped", async () => {
  dial.mockClear();
  redialer.lost(false);
  redialer.dialled();
  await pass(60_000);
  redialer.lost(false);
  redialer.stop();
  redialer.lost(false);
  await pass(60_000);
  expect(dial).not.toHaveBeenCalled();
});

it("has a tone for a loss that starts and ends in silence, and isn't loud", () => {
  const samples = toFloats(lostTone());
  expect(samples.length / OUTPUT_RATE).toBeCloseTo(0.36);
  expect([samples[0], samples.at(-1)]).toEqual([0, 0]);
  const peak = Math.max(...samples);
  expect(peak).toBeGreaterThan(0.15);
  expect(peak).toBeLessThan(0.25);
});
