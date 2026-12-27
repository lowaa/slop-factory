import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { VoiceOrder } from "../test/voice_order";
import { VoiceWalk } from "../test/voice_walk";

// In which order things come out of the desk: whether what is said is stopped
// before the microphone opens, say. The walks of desk_walk.test.ts take each way
// out by itself. order/desk.md has every order that came up in them, by what
// happened. `npx vitest run src/voice/desk_order.test.ts -u` writes it anew.
// VOICE_ORDER_DIR=<dir> writes all of each walk there, to be compared before and
// after a change that should change nothing.

const STEPS = 250;
const seeds = Array.from({ length: 60 }, (_, i) => i + 1);
const dir = process.env.VOICE_ORDER_DIR;

beforeEach(() => { vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] }); });
afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

// What the walk writes down of a step, without what was said and to whom.
const plain = (line: string) => line.slice(2).replace(/^\d+ says .*/, "words are written down").replace(/ (?:in \d+|held: .*)$/, "");

async function walk(seed: number) {
  const going = new VoiceWalk(seed);
  const order = new VoiceOrder(going.bench);
  const steps: [what: string, lines: string[]][] = [];
  const { log } = going;
  const push = log.push.bind(log);
  log.push = (...lines) => {
    for (const line of lines.filter(one => one.startsWith("# "))) {
      steps.at(-1)?.[1].push(...order.take());
      steps.push([plain(line), []]);
    }
    return push(...lines);
  };
  try {
    await going.begin();
    order.take();
    for (let i = 0; i < STEPS; i++) await going.step(); // oxlint-disable-line no-await-in-loop -- one after another
    steps.at(-1)![1].push(...order.take());
  } finally {
    going.bench.desk.leave();
  }
  return steps;
}

// The same steps in the same order are put together, from all walks.
const orders = new Map<string, Set<string>>();
let walked = 0;

it.each(seeds)("walk %i", async seed => {
  const steps = await walk(seed);
  for (const [what, lines] of steps) {
    if (lines.length > 1) orders.set(what, (orders.get(what) ?? new Set()).add(lines.join("; ")));
  }
  walked++;
  if (dir) await expect(steps.map(([what, lines]) => [`# ${what}`, ...lines.map(line => `  ${line}`), ""].join("\n")).join("")).toMatchFileSnapshot(`${dir}/order_${seed}.txt`);
});

it("does things in the same order as ever", async ({ skip }) => {
  skip(walked < seeds.length, "it takes all walks");
  const sections = [...orders].toSorted(([a], [b]) => a.localeCompare(b)).map(([what, all]) => `## ${what}\n\n${[...all].toSorted().map(one => `- ${one}\n`).join("")}`);
  await expect(`# In which order\n\n${sections.join("\n")}`).toMatchFileSnapshot("order/desk.md");
});
