import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { VoiceWalk } from "../test/voice_walk";

// Long walks through whatever may happen, in any order, which look for what must
// never be. A failure gives its seed and the last steps. VOICE_WALK_DIR=<dir>
// writes all of each walk there, to be compared before and after a change that
// should change nothing.

const STEPS = 250;
const seeds = Array.from({ length: 60 }, (_, i) => i + 1);
const dir = process.env.VOICE_WALK_DIR;

beforeEach(() => { vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] }); });
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

let walked = 0;
let interruptions = 0;

it.each(seeds)("walk %i comes to nothing that must never be", async seed => {
  const walk = new VoiceWalk(seed);
  try {
    await walk.begin();
    for (let i = 0; i < STEPS; i++) await walk.step(); // oxlint-disable-line no-await-in-loop -- one after another
    await walk.end();
    walked++;
    interruptions += walk.interruptions;
  } catch (error) {
    throw new Error(`${(error as Error).message}\n${walk.log.slice(-60).join("\n")}`, { cause: error });
  } finally {
    walk.bench.desk.leave();
    if (dir) await expect(walk.log.join("\n") + "\n").toMatchFileSnapshot(`${dir}/walk_${seed}.txt`);
  }
});

// Or no walk would find what goes wrong around one.
it("talks over what is said in some of them", ({ skip }) => {
  skip(walked < seeds.length, "it takes all walks");
  expect(interruptions).toBeGreaterThan(seeds.length);
});
