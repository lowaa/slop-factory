import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ReadinessWatch } from "./readiness_watch.ts";
import type { Readiness } from "./transport.ts";

const LOADING_MS = 5_000;
const LONGEST_MS = 30_000;
const loading: Readiness = { status: "not_ready", components: [] };
let answers: (Readiness | Promise<Readiness>)[];
const readiness = vi.fn((_signal?: AbortSignal) => Promise.resolve(answers.shift() ?? { status: "ready" as const, handsFree: true }));
const told = vi.fn();
let watch: ReadinessWatch;
let stop: () => void;

function visible(state: "visible" | "hidden") {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
}

beforeEach(() => {
  vi.useFakeTimers();
  visible("visible");
  answers = [];
  readiness.mockClear();
  told.mockClear();
  watch = new ReadinessWatch({ readiness });
  stop = () => {};
});
afterEach(() => {
  stop();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

async function start() {
  stop = watch.subscribe(told);
  await vi.advanceTimersByTimeAsync(0);
}

it("asks again until voice is ready, and then only when the page is returned to", async () => {
  answers = [{ status: "unreachable" }, loading];
  expect(watch.snapshot()).toBeUndefined();
  await start();
  expect(watch.snapshot()).toEqual({ status: "unreachable" });
  await vi.advanceTimersByTimeAsync(500);
  expect(watch.snapshot()).toEqual(loading);
  await vi.advanceTimersByTimeAsync(LOADING_MS);
  expect(watch.snapshot()).toEqual({ status: "ready", handsFree: true });
  await vi.advanceTimersByTimeAsync(LONGEST_MS * 3);
  expect(readiness).toHaveBeenCalledTimes(3);
  answers = [{ status: "refused" }];
  globalThis.dispatchEvent(new Event("focus"));
  await vi.advanceTimersByTimeAsync(0);
  expect(watch.snapshot()).toEqual({ status: "refused" });
  expect(told).toHaveBeenCalledTimes(4);
});

it.each(["unreachable", "refused"] as const)("asks less and less often while it is %s, and starts over for a return", async status => {
  vi.spyOn(Math, "random").mockReturnValue(0);
  answers = Array.from({ length: 100 }, () => ({ status }));
  await start();
  await vi.advanceTimersByTimeAsync(500 + 1000 + 2000 + 4000 + 8000 + 16_000);
  expect(readiness).toHaveBeenCalledTimes(7);
  await vi.advanceTimersByTimeAsync(LONGEST_MS - 1);
  expect(readiness).toHaveBeenCalledTimes(7);
  await vi.advanceTimersByTimeAsync(1);
  expect(readiness).toHaveBeenCalledTimes(8);
  globalThis.dispatchEvent(new Event("focus"));
  await vi.advanceTimersByTimeAsync(500);
  expect(readiness).toHaveBeenCalledTimes(10);
});

it("asks nothing while hidden, and at once when shown", async () => {
  answers = [loading];
  await start();
  visible("hidden");
  await vi.advanceTimersByTimeAsync(LONGEST_MS * 3);
  expect(readiness).toHaveBeenCalledTimes(1);
  visible("visible");
  document.dispatchEvent(new Event("visibilitychange"));
  await vi.advanceTimersByTimeAsync(0);
  expect(watch.snapshot()).toEqual({ status: "ready", handsFree: true });
});

it("goes by the last question asked", async () => {
  let late!: (r: Readiness) => void;
  answers = [new Promise(resolve => { late = resolve; }), loading];
  await start();
  watch.recheck();
  await vi.advanceTimersByTimeAsync(0);
  late({ status: "ready", handsFree: true });
  await vi.advanceTimersByTimeAsync(0);
  expect(watch.snapshot()).toEqual(loading);
});

it("asks nothing when nobody is listening", async () => {
  answers = [loading];
  await start();
  stop();
  watch.recheck();
  globalThis.dispatchEvent(new Event("focus"));
  await vi.advanceTimersByTimeAsync(LONGEST_MS);
  expect(readiness).toHaveBeenCalledTimes(1);
});
