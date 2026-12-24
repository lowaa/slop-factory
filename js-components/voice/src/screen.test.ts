import { afterEach, expect, it, vi } from "vitest";
import { keepScreenOn } from "./screen.ts";

afterEach(() => vi.unstubAllGlobals());

const release = vi.fn(() => Promise.resolve());
const settle = () => new Promise(resolve => { setTimeout(resolve); });

it("holds the screen until told otherwise, even before the browser has answered", async () => {
  vi.stubGlobal("navigator", { wakeLock: { request: () => Promise.resolve({ release }) } });
  const first = keepScreenOn();
  await settle();
  expect(release).not.toHaveBeenCalled();
  first();
  expect(release).toHaveBeenCalledTimes(1);
  keepScreenOn()();
  await settle();
  expect(release).toHaveBeenCalledTimes(2);
});

it("does without where the browser can't or won't", async () => {
  vi.stubGlobal("navigator", {});
  keepScreenOn()();
  vi.stubGlobal("navigator", { wakeLock: { request: () => Promise.reject(new Error("low battery")) } });
  keepScreenOn()();
  await settle();
});
