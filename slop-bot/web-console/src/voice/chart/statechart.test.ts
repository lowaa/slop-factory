import { describe, expect, it } from "vitest";
import { ignored, Statechart, type Region, type Regions } from "./statechart";

// The contract of whatever engine is behind Statechart, by its interface alone.
// Another engine has to pass this file as it stands. What is expected is written
// out, as nothing else here would notice an engine that takes the wrong move.

interface Context { count: number; last?: string }
type Event = { type: "GO"; by: number } | { type: "REST" } | { type: "CALL" } | { type: "NOBODYS" };
interface Effect { do: string; count?: number; seen?: object }
type Of<K extends Event["type"]> = Region<"still" | "going", K, Context, Event, Effect>;
type Going = Of<"GO" | "REST">["states"]["still"]["GO"];

const go = { type: "GO", by: 2 } as const;
const start: Context = { count: 0 };

// goes is a region that does just that at GO, when it is still.
const goes = (GO: Going): Of<"GO" | "REST"> => ({
  starts: "still", states: { still: { GO, REST: ignored }, going: { GO: ignored, REST: [{ to: "still" }] } },
});

const chartOf = <R extends Regions<Event>>(regions: R) => new Statechart<R, Context, Event, Effect>({ regions, context: start });
const when = (name: string, holds: (context: Context, event: Event, at: Readonly<Record<string, string>>) => boolean) => ({ name, holds });
const fails = () => { throw new Error("no such thing"); };
const says = (name: string) => () => ({ do: [{ do: name }] });

// counts goes only if nothing was counted before the event.
const counts = (name: string) => goes([
  { when: when("none yet", ({ count }) => count === 0), to: "going", act: ({ count }, { by }) => ({ keep: { count: count + by }, do: [{ do: name, count }] }) },
  { act: says("too late") },
]);
// beside goes only if the other region was still before the event.
const beside = (other: string) => goes([{ when: when("the other is still", (_context, _event, at) => at[other] === "still"), to: "going" }, { act: says("missed it") }]);

// frozen throws at whoever changes any of it.
function frozen<T>(all: T): T {
  if (all && typeof all === "object") for (const one of Object.values(Object.freeze(all))) frozen(one);
  return all;
}

describe("which move is taken", () => {
  const three = chartOf({ one: goes([
    { when: when("under 5", ({ count }) => count < 5), act: says("first") },
    { when: when("under 10", ({ count }) => count < 10), to: "going", act: says("second") },
    { act: says("last") },
  ]) });
  it.each([
    [1, "first", "still"], [7, "second", "going"], [12, "last", "still"],
  ] as const)("is the first whose condition holds, with a count of %i", (count, named, state) => {
    expect(three.next({ at: { one: "still" }, context: { count } }, go)).toEqual({ snapshot: { at: { one: state }, context: { count } }, effects: [{ do: named }] });
  });

  it("goes by the event as well", () => {
    const big = chartOf({ one: goes([{ when: when("big", (_, event) => event.type === "GO" && event.by > 2), to: "going" }, {}]) });
    expect(big.next(big.begin(), { type: "GO", by: 3 }).snapshot.at).toEqual({ one: "going" });
    expect(big.next(big.begin(), go).snapshot.at).toEqual({ one: "still" });
  });

  it("goes by the context from before the event, whatever a region before it changes", () => {
    const two = chartOf({ first: counts("first"), second: counts("second") });
    expect(two.next(two.begin(), go)).toEqual({
      snapshot: { at: { first: "going", second: "going" }, context: { count: 4 } }, effects: [{ do: "first", count: 0 }, { do: "second", count: 2 }],
    });
  });

  it("goes by the states of all regions from before the event, those written later included", () => {
    const two = chartOf({ first: beside("second"), second: beside("first") });
    const { snapshot, effects } = two.next(two.begin(), go);
    expect({ at: snapshot.at, effects }).toEqual({ at: { first: "going", second: "going" }, effects: [] });
    expect(two.next({ at: { first: "still", second: "going" }, context: start }, go).effects).toEqual([{ do: "missed it" }]);
  });

  it("is that of the state it is in", () => {
    const one = chartOf({ one: goes([{ to: "going" }]) });
    const there = one.next(one.begin(), go).snapshot;
    expect(one.next(there, go).snapshot.at).toEqual({ one: "going" });
    expect(one.next(there, { type: "REST" }).snapshot.at).toEqual({ one: "still" });
  });
});

describe("what comes of it", () => {
  // Named so that no order but that of writing comes out right.
  const three = chartOf({
    middle: goes([{ act: ({ count }, { by }) => ({ keep: { count: count + by, last: "middle" }, do: [{ do: "m1", count }, { do: "m2" }] }) }]),
    zebra: goes([{ to: "going", act: ({ count }) => ({ keep: { count: count * 10 }, do: [{ do: "z", count }] }) }]),
    ant: goes([{ act: ({ count, last }) => ({ do: [{ do: `a after ${last}`, count }] }) }]),
  });

  it("is done in the order of the regions, each going on from what those before it changed", () => {
    const { snapshot, effects } = three.next(three.begin(), go);
    expect(effects).toEqual([{ do: "m1", count: 0 }, { do: "m2" }, { do: "z", count: 2 }, { do: "a after middle", count: 20 }]);
    expect(snapshot).toEqual({ at: { middle: "still", zebra: "going", ant: "still" }, context: { count: 20, last: "middle" } });
    // And again from there, where one of them has nothing to do.
    expect(three.next(snapshot, go).effects).toEqual([{ do: "m1", count: 20 }, { do: "m2" }, { do: "a after middle", count: 22 }]);
  });

  it("stays in its state without a to, and acts all the same", () => {
    const one = chartOf({ one: goes([{ act: ({ count }, { by }) => ({ keep: { count: count + by }, do: [{ do: "stays" }] }) }]) });
    expect(one.next(one.begin(), go)).toEqual({ snapshot: { at: { one: "still" }, context: { count: 2 } }, effects: [{ do: "stays" }] });
  });

  it("acts once when it goes to the state it is in", () => {
    const one = chartOf({ one: goes([{ to: "still", act: ({ count }, { by }) => ({ keep: { count: count + by }, do: [{ do: "again" }] }) }]) });
    expect(one.next(one.begin(), go)).toEqual({ snapshot: { at: { one: "still" }, context: { count: 2 } }, effects: [{ do: "again" }] });
  });

  it("goes without acting, and acts to no effect", () => {
    const two = chartOf({ goer: goes([{ to: "going" }]), idler: goes([{ to: "going", act: () => ({}) }]) });
    expect(two.next(two.begin(), go)).toEqual({ snapshot: { at: { goer: "going", idler: "going" }, context: start }, effects: [] });
  });

  it("keeps what an act doesn't name, and forgets what it says is undefined", () => {
    const one = chartOf({ one: goes([{ act: () => ({ keep: { last: undefined } }) }]) });
    expect(one.next({ at: { one: "still" }, context: { count: 3, last: "x" } }, go).snapshot.context).toEqual({ count: 3 });
  });

  it("hands on the very effects that an act names", () => {
    const effect: Effect = { do: "this one" };
    const one = chartOf({ one: goes([{ act: () => ({ do: [effect] }) }]) });
    expect(one.next(one.begin(), go).effects[0]).toBe(effect);
  });
});

describe("what changes nothing", () => {
  const two = chartOf({
    one: goes([{ to: "going" }]),
    caller: { starts: "still", states: { still: { CALL: [{ act: ({ count }) => ({ keep: { count: count + 1 }, do: [{ do: "calls" }] }) }] }, going: { CALL: ignored } } } satisfies Of<"CALL">,
  });

  it.each([
    ["is ignored", { type: "REST" }], ["no region knows", { type: "NOBODYS" }],
  ] as const)("is an event that %s", (_, event) => {
    expect(two.next(two.begin(), event)).toEqual({ snapshot: two.begin(), effects: [] });
  });

  it("is, for a region, an event that it doesn't know", () => {
    expect(two.next(two.begin(), { type: "CALL" })).toEqual({ snapshot: { at: { one: "still", caller: "still" }, context: { count: 1 } }, effects: [{ do: "calls" }] });
    expect(two.next(two.begin(), go)).toEqual({ snapshot: { at: { one: "going", caller: "still" }, context: start }, effects: [] });
  });
});

describe("what it is given and gives", () => {
  const adds = goes([{ act: context => ({ keep: { count: context.count + 1 }, do: [{ do: "saw", seen: context }] }) }]);

  it("begins where each region starts, with the context it was given, every time", () => {
    const two = chartOf({ first: goes([{ to: "going" }]), second: { ...goes([{}]), starts: "going" } });
    two.next(two.begin(), go);
    expect(two.begin()).toEqual({ at: { first: "still", second: "going" }, context: { count: 0 } });
  });

  it("leaves the snapshot and the event as they were, and makes the same of the same", () => {
    const two = chartOf({ first: adds, second: goes([{ to: "going", act: ({ count }, { by }) => ({ keep: { count: count + by } }) }]) });
    const before = frozen({ at: { first: "still", second: "still" }, context: { count: 5 } } as const);
    const once = two.next(before, frozen({ ...go }));
    expect(before).toEqual({ at: { first: "still", second: "still" }, context: { count: 5 } });
    // Something else in between makes no difference.
    two.next(once.snapshot, { type: "REST" });
    expect(two.next(before, go)).toEqual(once);
    expect(once.snapshot).toEqual({ at: { first: "still", second: "going" }, context: { count: 8 } });
  });

  it("never changes a context that an act was given, as an effect may hold on to it", () => {
    const three = chartOf({ first: adds, second: adds, third: adds });
    expect(three.next(three.begin(), go).effects.map(({ seen }) => seen)).toEqual([{ count: 0 }, { count: 1 }, { count: 2 }]);
  });

  it("lets out what a condition or an act throws, and can go on from before", () => {
    const one = chartOf({ one: goes([{ when: when("fails", (_, event) => event.type === "GO" && event.by === 1 && fails()), to: "going" }, { act: (_, { by }) => by === 2 ? fails() : {} }]) });
    const before = one.begin();
    expect(() => one.next(before, { type: "GO", by: 1 })).toThrow("no such thing");
    expect(() => one.next(before, go)).toThrow("no such thing");
    expect(one.next(before, { type: "GO", by: 3 })).toEqual({ snapshot: before, effects: [] });
  });
});

describe("what it tells of itself", () => {
  const moves: Going = [{ when: when("some", ({ count }) => count > 0), to: "going" }, {}];
  const two = chartOf({ first: goes(moves), second: { starts: "still", states: { still: { CALL: [{}] }, going: { CALL: ignored } } } satisfies Of<"CALL"> });

  it("knows every state at every event that its region knows, in the order they are written in", () => {
    expect(two.everywhere().map(({ region, state, event }) => `${region}.${state} at ${event}`)).toEqual([
      "first.still at GO", "first.still at REST", "first.going at GO", "first.going at REST", "second.still at CALL", "second.going at CALL",
    ]);
    expect(Object.keys(two.regions)).toEqual(["first", "second"]);
  });

  it("gives the moves of a place as they were written, and tells ignored from unknown", () => {
    expect(two.moves({ region: "first", state: "still", event: "GO" })).toEqual(moves);
    expect(two.moves({ region: "first", state: "still", event: "REST" })).toBe(ignored);
    expect(two.moves({ region: "first", state: "still", event: "CALL" })).toBeUndefined();
  });
});

describe("what is refused before anything happens", () => {
  const some = when("some", ({ count }) => count > 0);
  it.each<[string, Going]>([
    ["a last move that has a condition", [{ when: some }]],
    ["an earlier one that has none", [{ to: "going" }, { when: some }, {}]],
    ["two that have none", [{}, {}]],
    ["no move at all", []],
  ])("%s", (_, all) => {
    expect(() => chartOf({ fine: goes([{}]), wrong: goes(all) })).toThrow("wrong.still at GO");
  });

  // The types forbid it too, as long as nobody casts.
  it("a state that isn't there", () => {
    const nowhere = "nowhere" as "going";
    expect(() => chartOf({ wrong: goes([{ to: nowhere }]) }).begin()).toThrow("nowhere");
    expect(() => chartOf({ wrong: { ...goes([{}]), starts: nowhere } }).begin()).toThrow("nowhere");
  });
});
