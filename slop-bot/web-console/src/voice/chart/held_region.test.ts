import { describe, expect, it } from "vitest";
import type { Question, Utterance } from "../outbox";
import type { Words } from "../spoken_request";
import { deskChart, type Context, type Event } from "./desk_chart";
import { dismissalIn, isCalm, type Around } from "./held_region";
import { openId } from "./question_region";

const chat = { id: "7", title: "Garden" };
const one: Context["held"][number] = { key: 1, why: "brief", chat, text: "Then.", doubts: [] };
const question: Question = { key: 1, why: "doubts", chat, text: "Merge ticket 47", doubts: [], aloud: true };
const command: Context["command"] = { ...one, aloud: true, ask: { kind: "held", held: 1 } };
const id = openId({ question })!;

type At = ReturnType<typeof deskChart.begin>["at"];
function at(where: Partial<At>, context: Partial<Context> = {}) {
  const begun = deskChart.begin();
  return {
    at: { ...begun.at, link: "connected" as const, microphone: "hands_free" as const, ...where },
    context: { ...begun.context, visit: { id: "7" }, held: [one], heldKeys: 1, news: [1], ...context },
  };
}

describe("a moment to tell of what is held", () => {
  const around: Around = { busy: false, quiet: false };
  const says: Words = { text: "Done.", source: "reply" };

  it.each([
    ["is when nothing else goes on", at({}), {}, true],
    ["lasts until it is told", at({ held: "due" }), {}, true],
    ["isn’t with nothing to tell of", at({}, { news: [] }), {}, false],
    ["isn’t once that is told", at({ held: "told" }), {}, false],
    ["isn’t without hands-free", at({ microphone: "idle" }), {}, false],
    ["isn’t while the user speaks", at({ microphone: "hearing" }), {}, false],
    ["isn’t while the button is held", at({ microphone: "holding" }), {}, false],
    ["isn’t without a call", at({ link: "lost" }), {}, false],
    ["isn’t while the page shows something else", at({}, { away: true }), {}, false],
    ["isn’t while what the user said is on its way", at({}), { busy: true }, false],
    ["isn’t in quiet hours", at({}), { quiet: true }, false],
    ["isn’t while something is asked", at({}, { question }), {}, false],
    ["isn’t while a command is asked about", at({ command: "asking" }, { command }), {}, false],
    ["isn’t while the page looks for a chat", at({ command: "seeking" }), {}, false],
    ["isn’t while ending a turn is asked about", at({}, { doubtfulCancel: { chat, turn: "10", why: "misheard", aloud: true, elsewhere: false } }), {}, false],
    ["isn’t while something is said", at({}, { playing: [{ key: 1, words: says, milestone: false }] }), {}, false],
  ] as const)("%s", (_, now, how, calm) => { expect(isCalm(now, { ...around, ...how })).toBe(calm); });
});

describe("what is said over a question", () => {
  const all = "Dismiss all held messages.";
  it.each([
    ["clears what is held if it says so outright", "Dismiss the held message.", {}, id, { do: "dismiss_held", key: 1, all: false }],
    ["clears all of it if it says that", all, {}, id, { do: "dismiss_held", key: 1, all: true }],
    ["is an answer if it may be about the question", "Dismiss that.", {}, id, undefined],
    ["sends nothing that is held", "Send the held message.", {}, id, undefined],
    ["is an answer with nothing held", all, { held: [] }, id, undefined],
    ["is an answer if that is what is asked", all, { command, question: undefined }, openId({ command }), undefined],
    ["clears nothing once the question is gone", all, {}, "another", undefined],
  ] as const)("%s", (...[, text, context, about, does]) => {
    expect(dismissalIn(at({}, { question, ...context }).context, { id: about!, text })).toEqual(does);
  });
});

const after = (event: Event, context: Partial<Context>) => deskChart.next(at({ command: "asking" }, { command, ...context }), event).snapshot;

describe("what is held and asked about", () => {
  it("is still asked about if it can’t be sent, as it is gone", () => {
    expect(after({ type: "SEND_HELD", key: 1 }, {}).at.command).toBe("idle");
    expect(after({ type: "SEND_HELD", key: 1 }, { held: [] }).at.command).toBe("asking");
  });

  it("is asked about no more once the user taps to dismiss that one, and only that", () => {
    const dismiss = { type: "DISMISS_HELD", all: false, aloud: false } as const;
    expect(after({ ...dismiss, key: 1 }, {}).at.command).toBe("idle");
    expect(after({ ...dismiss, key: 2 }, {}).at.command).toBe("asking");
    expect(after({ ...dismiss, key: 1, aloud: true }, {}).at.command).toBe("asking");
  });
});

it("holds eight at most, with none to tell of that isn’t held", () => {
  const words: Utterance = { chat, text: "Then.", doubts: [] };
  let now: ReturnType<typeof deskChart.begin> = at({}, { held: [], heldKeys: 0, news: [] });
  let effects: ReturnType<typeof deskChart.next>["effects"] = [];
  for (let i = 0; i < 9; i++) ({ snapshot: now, effects } = deskChart.next(now, { type: "HOLD", words, why: "brief" }));
  expect(now.context.held.map(({ key }) => key)).toEqual([2, 3, 4, 5, 6, 7, 8, 9]);
  expect(now.context.news).toEqual([2, 3, 4, 5, 6, 7, 8, 9]);
  expect(now.context.unsent.map(({ key }) => key)).toEqual([1]);
  expect(effects).toEqual([{ do: "start_clearing", key: 9 }, { do: "stop_clearing", key: 1 }]);
});

it.each([
  ["Cleared.", { key: 3, all: false }], ["All 3 cleared.", { key: 3, all: true }], ["2 cleared.", { key: 2, all: true }], ["Cleared.", { key: 1, all: true }], ["That one had already gone.", { key: 9, all: false }],
])("says what became of an order to dismiss: %s %j", (text, which) => {
  const held = [1, 2, 3].map(key => Object.assign({}, one, { key }));
  const { effects } = deskChart.next(at({}, { held }), { type: "DISMISS_HELD", aloud: true, ...which });
  expect(effects.filter(effect => effect.do === "tell")).toEqual([{ do: "tell", text, aside: true }]);
});

it.each([
  ["held", { held: [{ ...one, why: "distant", level: -50, turn: "10" }] }], ["put away", { held: [], unsent: [{ ...one, why: "distant", level: -50, turn: "10" }] }],
] as const)("sends what was %s in no doubt, at a tap that lets the page speak", (_, context) => {
  const { snapshot, effects } = deskChart.next(at({ held: "due" }, context), { type: "SEND_HELD", key: 1 });
  expect(effects).toEqual([
    { do: "stop_clearing", key: 1 }, { do: "stop_timer", timer: "news" }, { do: "unlock" }, { do: "notice" }, { do: "take_for_usual", level: -50 },
    { do: "send_anyway", said: { chat, turn: "10" }, words: { ...one, why: "distant", level: -50, turn: "10", doubts: [] } },
  ]);
  expect([snapshot.context.held, snapshot.context.unsent]).toEqual([[], []]);
});

const look = (hidden: boolean, context: Partial<Context> = {}) => deskChart.next(at({}, context), { type: "REST_HELD", hidden }).effects;

it("gives what is held no more time for what changes nothing", () => {
  expect(look(false)).toEqual([]);
  expect(look(true)).toEqual([{ do: "stop_clearing", key: 1 }]);
  expect(look(true, { resting: true })).toEqual([]);
  expect(look(false, { resting: true })).toEqual([{ do: "start_clearing", key: 1 }]);
});
