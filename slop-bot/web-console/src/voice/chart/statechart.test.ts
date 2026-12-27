import { expect, it } from "vitest";
import { ignored, Statechart, type Region } from "./statechart";

interface Context { count: number }
type Event = { type: "GO"; by: number } | { type: "REST" };
interface Effect { do: string; count: number }
type Of<S extends string> = Region<S, "GO" | "REST", Context, Event, Effect>;

const counts = (name: string): Of<"still" | "going"> => ({
  starts: "still",
  states: {
    still: {
      GO: [
        { when: { name: "none yet", holds: ({ count }) => count === 0 }, to: "going", act: ({ count }, { by }) => ({ keep: { count: count + by }, do: [{ do: name, count }] }) },
        { act: ({ count }) => ({ do: [{ do: `${name} stays`, count }] }) },
      ],
      REST: ignored,
    },
    going: { GO: ignored, REST: [{ to: "still" }] },
  },
});

const chart = new Statechart<{ first: Of<"still" | "going">; second: Of<"still" | "going"> }, Context, Event, Effect>({
  regions: { first: counts("first"), second: counts("second") }, context: { count: 0 },
});

// What a region decides doesn't depend on where it is written, but what it is
// given of the context does, and so does the order of what is to be done.
it("has every region decide by what was before the event, and act in the order they are written in", () => {
  const { snapshot, effects } = chart.next(chart.begin(), { type: "GO", by: 2 });
  expect(snapshot).toEqual({ at: { first: "going", second: "going" }, context: { count: 4 } });
  expect(effects).toEqual([{ do: "first", count: 0 }, { do: "second", count: 2 }]);
});

it("leaves what it was given as it was", () => {
  const before = chart.begin();
  chart.next(before, { type: "GO", by: 1 });
  expect(before).toEqual({ at: { first: "still", second: "still" }, context: { count: 0 } });
});

it("does the first move that may be, and nothing for what is ignored", () => {
  const before = { at: { first: "still", second: "going" }, context: { count: 1 } } as const;
  expect(chart.next(before, { type: "GO", by: 1 })).toEqual({ snapshot: before, effects: [{ do: "first stays", count: 1 }] });
});

it("wants to know what happens when no condition holds", () => {
  const { still, going } = counts("first").states;
  const open: Of<"still" | "going"> = { starts: "still", states: { going, still: { ...still, GO: still.GO.slice(0, 1) as typeof still.GO } } };
  expect(() => new Statechart<{ open: typeof open }, Context, Event, Effect>({ regions: { open }, context: { count: 0 } })).toThrow("open.still at GO");
});
