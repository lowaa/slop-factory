import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { knownFaults } from "../test/known_faults";
import { VoiceBench } from "../test/voice";

beforeEach(() => { vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] }); });
afterEach(() => { vi.useRealTimers(); });

// It is also what this file has to test while the list is empty.
it("tells each fault apart", () => {
  expect(new Set(knownFaults.map(({ what }) => what)).size).toBe(knownFaults.length);
});

// Once one is put right it fails here, and is to be taken off the list.
it.each(knownFaults)("#$ticket is still there: $what", async ({ ticket, happens }) => {
  const b = new VoiceBench();
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  expect(await happens(b), `it no longer happens: take it off knownFaults, if #${ticket} was meant to be put right`).toBe(true);
  b.desk.leave();
});
