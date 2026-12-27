import { vi } from "vitest";
import type { VoiceBench } from "./voice";

// How far the test speaker's output lags behind what it was given.
export const LAG_MS = 40;
const HEARTBEAT_MS = 5000;

// pass lets time go by, on fake timers. Slop Voice says every few seconds that
// it is still there, or the page would take the connection for lost.
export async function pass(b: VoiceBench, ms: number) {
  for (let left = ms; left > 0; left -= HEARTBEAT_MS) {
    await vi.advanceTimersByTimeAsync(Math.min(left, HEARTBEAT_MS)); // oxlint-disable-line no-await-in-loop -- time goes by
    await b.stream.receive({ kind: "heartbeat" }); // oxlint-disable-line no-await-in-loop -- as above
  }
}

// heardOut has the question be heard to its end, the device's lag included.
export async function heardOut(b: VoiceBench) {
  b.sounds();
  await b.endsQuestion();
  await vi.advanceTimersByTimeAsync(LAG_MS);
}
