import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Reconnector, type Connection } from "./reconnector";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

function held(options?: { background: boolean }) {
  const signals: AbortSignal[] = [];
  const connection: Connection = {
    read(signal, heard) {
      signals.push(signal);
      heard.batch();
      return new Promise(() => {});
    },
    status() {},
    failed: () => "retry",
  };
  return { signals, stop: new Reconnector(connection, options).watch() };
}

function hide(hidden: boolean) {
  vi.spyOn(document, "hidden", "get").mockReturnValue(hidden);
  document.dispatchEvent(new Event("visibilitychange"));
}

it("backs off to ten seconds, starts again after a batch and stops for good", async () => {
  const times: number[] = [];
  const start = Date.now();
  const stop = new Reconnector({
    async read(_, heard) {
      times.push(Date.now() - start);
      if (times.length === 8) heard.batch();
      throw new Error("lost");
    },
    status() {},
    failed: () => "retry",
  }).watch();
  await vi.advanceTimersByTimeAsync(46500);
  stop();
  const gaps = times.slice(1).map((time, i) => time - times[i]);
  expect(gaps).toEqual([500, 1000, 2000, 4000, 8000, 10000, 10000, 500, 1000, 2000, 4000]);
  await vi.advanceTimersByTimeAsync(60000);
  window.dispatchEvent(new Event("online"));
  expect(times).toHaveLength(12);
});

it("keeps a background stream while hidden and replaces it only once it is stale", () => {
  const { signals, stop } = held({ background: true });
  hide(true);
  hide(false);
  expect(signals).toHaveLength(1);
  expect(signals[0].aborted).toBe(false);
  // Suspended: the clock moves on but no timer fires.
  vi.setSystemTime(Date.now() + 15000);
  hide(false);
  expect(signals).toHaveLength(2);
  expect(signals[0].aborted).toBe(true);
  window.dispatchEvent(new Event("pagehide"));
  expect(signals[1].aborted).toBe(true);
  window.dispatchEvent(new Event("pageshow"));
  expect(signals).toHaveLength(3);
  stop();
  expect(signals[2].aborted).toBe(true);
});

it("drops a foreground stream while hidden", () => {
  const { signals, stop } = held();
  hide(true);
  expect(signals[0].aborted).toBe(true);
  expect(signals).toHaveLength(1);
  hide(false);
  expect(signals).toHaveLength(2);
  stop();
});
