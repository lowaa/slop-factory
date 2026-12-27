import type { Mode } from "@slop-factory/voice";
import { describe, expect, it } from "vitest";
import { describeChart } from "../../test/chart_drawing";
import { explore, stuck } from "../../test/explore";
import type { Snapshot as Opened } from "../voice_chat";
import { deskChart, type Context, type DeskSnapshot, type Effect, type Event, type Timer } from "./desk_chart";

// Everything that can happen, in every state that can be reached, and what must
// always hold there.

interface World {
  call: "none" | Mode;
  timers: Timer[];
  following: boolean;
  // The attempt to open a chat that hasn't been answered.
  asked?: number;
}

const opened: Opened = { chat: undefined as never, messages: [], cursor: "" };

// Each kind of event, in the variants that make a difference. A new kind has to
// be put here for this to compile.
const variants: { [T in Event["type"]]: (attempt: number) => Extract<Event, { type: T }>[] } = {
  PRESS: () => [{ type: "PRESS" }],
  HANDS_FREE_ON: () => [{ type: "HANDS_FREE_ON" }],
  HANDS_FREE_OFF: () => [true, false].map(stays => ({ type: "HANDS_FREE_OFF", stays })),
  REDIAL: () => (["first", "recovery"] as const).map(reason => ({ type: "REDIAL", reason })),
  LINK_OPENED: () => (["first", "recovery"] as const).flatMap(reason => [true, false].map(idle => ({ type: "LINK_OPENED" as const, reason, idle }))),
  LINK_LOST: () => [true, false].map(failed => ({ type: "LINK_LOST", failed })),
  LEAVE: () => [{ type: "LEAVE" }],
  SELECT: () => [{ type: "SELECT", chat: "7", made: false }, { type: "SELECT", chat: "8", made: false }, { type: "SELECT", chat: "8", made: true }, { type: "SELECT", made: false }],
  RETRY: () => [{ type: "RETRY" }],
  RETURNED: () => [{ type: "RETURNED" }],
  REOPEN_DUE: () => [true, false].map(seen => ({ type: "REOPEN_DUE", seen })),
  CHAT_OPENED: attempt => [attempt, attempt - 1].map(one => ({ type: "CHAT_OPENED", attempt: one, opened })),
  CHAT_REFUSED: attempt => [attempt, attempt - 1].map(one => ({ type: "CHAT_REFUSED", attempt: one })),
  CHAT_UNREACHABLE: attempt => [attempt, attempt - 1].map(one => ({ type: "CHAT_UNREACHABLE", attempt: one })),
  FOLLOWING: () => (["connecting", "live", "reconnecting", "offline", "unavailable"] as const).map(status => ({ type: "FOLLOWING", status })),
  CUT_OFF_DUE: () => [{ type: "CUT_OFF_DUE" }],
};

const ends = (event: Event): Timer | undefined => event.type === "CUT_OFF_DUE" ? "cut_off" : event.type === "REOPEN_DUE" ? "reopening" : undefined;

function carryOut(before: World, event: Event, effects: Effect[]): World {
  const world = { ...before, timers: before.timers.filter(timer => timer !== ends(event)) };
  if ("attempt" in event && event.attempt === world.asked) world.asked = undefined;
  for (const effect of effects) {
    if (effect.do === "call") {
      if (world.call !== "none") throw new Error("a second call is made beside the first");
      world.call = effect.mode;
    } else if (effect.do === "hang_up" || effect.do === "mourn_call") world.call = "none";
    else if (effect.do === "stop_timer" || effect.do === "start_timer") {
      world.timers = [...world.timers.filter(timer => timer !== effect.timer), ...(effect.do === "start_timer" ? [effect.timer] : [])];
    } else if (effect.do === "stop_following") world.following = false;
    else if (effect.do === "show_chat") world.following = true;
    else if (effect.do === "open_chat") world.asked = effect.attempt;
  }
  return world;
}

const { places, steps, moves, untaken } = explore<typeof deskChart.regions, Context, Event, Effect, World>({
  chart: deskChart,
  world: { call: "none", timers: [], following: false },
  // A timer that doesn't run can't go off, and what was asked for is answered once.
  events: ({ context: { attempt } }, { timers, asked }) => Object.values(variants).flatMap((all): Event[] => all(attempt)).filter(event => {
    const timer = ends(event);
    return timer ? timers.includes(timer) : !("attempt" in event) || event.attempt !== attempt || asked === attempt;
  }),
  carryOut,
  // How often a chat was asked for doesn't matter, but whether an answer is due.
  key: ({ at, context: { attempt, ...context } }, { asked, ...world }) => ({ at, context, world, due: asked === attempt, late: asked !== undefined && asked !== attempt }),
});

const isJoined = ({ at }: DeskSnapshot) => ["joining", "live", "shaky", "cut_off", "gone"].includes(at.chat);
const story = ({ path }: { path: Event[] }) => path.map(event => JSON.stringify(event));

// always holds in every place, or is told with what led to where it doesn't.
function always(rule: (snapshot: DeskSnapshot, world: World) => boolean) {
  const broken = places.find(({ snapshot, world }) => !rule(snapshot, world));
  expect(broken && story(broken)).toBeUndefined();
}

describe("in every state that can be reached", () => {
  it("has every move come up", () => {
    expect(untaken).toEqual([]);
  });

  it("has a call as long as the link is up or coming up, and never two", () => {
    always(({ at }, { call }) => (call !== "none") === (at.link === "dialling" || at.link === "connected"));
  });

  it("follows the chat that is open, and none that was left", () => {
    always((snapshot, { following }) => following === isJoined(snapshot));
  });

  it("has a timer run only where its end is waited for", () => {
    always(({ at }, { timers }) => timers.includes("cut_off") === (at.chat === "shaky"));
    always(({ at }, { timers }) => !timers.includes("reopening") || at.chat === "unreachable");
  });

  it("waits for a chat only while one was asked for", () => {
    always(({ at, context }, { asked }) => at.chat !== "opening" || asked === context.attempt);
    always(({ at, context }) => (at.chat === "none") === !context.visit);
  });

  it("makes nothing of an answer that comes too late", () => {
    const late = steps.filter(({ event, from }) => "attempt" in event && event.attempt !== from.snapshot.context.attempt);
    expect(late.length).toBeGreaterThan(0);
    for (const { from, after, effects } of late) {
      expect(effects).toEqual([]);
      expect(after).toEqual(from.snapshot);
    }
  });

  it("says that all is back only until the next press", () => {
    for (const { after } of steps.filter(({ event: { type } }) => type === "PRESS" || type === "HANDS_FREE_ON")) expect(after.context.recovered).toBe(false);
  });

  it("has a way on to a chat in reach and a call", () => {
    expect(stuck(places, steps, ({ snapshot: { at } }) => at.link === "connected" && at.chat === "live").map(story)).toEqual([]);
  });
});

const intro = `# What the Voice page is doing

Made from the chart itself (\`slop-bot/web-console/src/voice/chart/\`) by
\`npx vitest run src/voice/chart/desk_chart.test.ts -u\` in \`slop-bot/web-console\`.
Don't edit it: that test fails when it is stale.

The regions go on side by side, and an event is for all that have anything to do
with it. A state's moves are tried in order, and the first whose condition holds
is taken. "Does" is what the page then carries out, in that order. What isn't
here yet is in \`voice_desk.ts\`.
`;

it("is as the docs have it", async () => {
  await expect(`${intro}\n${describeChart(deskChart, moves)}\n`).toMatchFileSnapshot("../../../../docs/voice_chart.md");
});
