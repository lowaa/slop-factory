import { describe, expect, it } from "vitest";
import type { Question } from "../outbox";
import { SpokenRequest, type Words } from "../spoken_request";
import { deskChart, type Context } from "./desk_chart";
import { listens, mayStop, type Beside } from "./listening";
import { openId } from "./question_region";

const open: Question = { key: 1, why: "doubts", chat: { id: "7", title: "Garden" }, text: "Merge ticket 47", doubts: [], aloud: true };
const id = openId({ question: open })!;
const reading = { id, words: { text: "Is that right?", source: "announcement" as const }, nth: 1, left: 1, stoppable: true };
const beside: Beside = { chat: true, deaf: false, uninterrupted: false };
const plays = (...all: Partial<Words>[]) => all.map((words, key) => ({ key, words: { text: "", source: "reply" as const, ...words }, milestone: false }));
const its = { source: "announcement" as const, question: id };

type At = ReturnType<typeof deskChart.begin>["at"];
function at(where: Partial<At>, context: Partial<Context> = {}) {
  const begun = deskChart.begin();
  return { at: { ...begun.at, microphone: "hands_free" as const, ...where }, context: { ...begun.context, ...context } };
}
const asked = (question: At["question"], context: Partial<Context> = {}) => at({ question }, { question: open, reading, ...context });

const about = (asking: boolean) => ({ request: new SpokenRequest(open.chat), saying: 0, parts: [], asking });

// What the user is taken to say as they begin.
const began = (now: ReturnType<typeof at>) => deskChart.next(now, {
  type: "SPEECH_BEGAN", utterance: 1, facing: { chat: open.chat }, request: new SpokenRequest(open.chat), repeats: false, page: [], uninterrupted: false, owed: false,
}).snapshot.context.begun!.said;

describe("a hands-free microphone", () => {
  it.each([
    ["listens when nothing is asked", at({}), "yes"],
    ["listens while a reply is read, for the user to talk over it", at({}, { playing: plays({}) }), "yes"],
    ["is off while muted", at({}, { muted: true }), "no"],
    ["is off while the page shows something else", at({}, { away: true }), "no"],
    ["is off while muted, though the user is talking", at({ microphone: "hearing" }, { muted: true }), "no"],
    ["is off while only the screen can say whether to cancel", at({}, { doubtfulCancel: { chat: open.chat, turn: "10", why: "misheard", aloud: false, elsewhere: false } }), "no"],
    ["is off while only the screen can answer", asked("on_screen", { question: { ...open, aloud: false } }), "no"],
    ["is off once only the screen can answer, though it was being read", asked("being_read", { question: { ...open, aloud: false }, playing: plays(its) }), "no"],
    ["lets the user finish, whatever is asked meanwhile", at({ microphone: "hearing" }, { question: { ...open, aloud: false } }), "yes"],
    ["is paused while the question's words are looked for", asked("wording", { reading: undefined }), "paused"],
    ["hears “stop” while the question is read", asked("being_read", { playing: plays(its) }), "yes"],
    ["hears none if the question sounds like one", asked("being_read", { playing: plays(its), reading: { ...reading, stoppable: false } }), "paused"],
    ["hears none while something else is said first", asked("being_read", { playing: plays({}, its) }), "paused"],
    ["hears “stop” whatever waits behind the question", asked("being_read", { playing: plays(its, {}) }), "yes"],
    ["goes on as the user talks over the question, with a reply behind it", asked("being_read", { playing: plays({}) }), "yes"],
    ["is paused for the words of a question that was read before", asked("wording", { playing: plays({}) }), "paused"],
    ["is paused while the end of it still sounds", asked("dying_away", { reading: { ...reading, stoppable: false } }), "paused"],
    ["listens for the answer", asked("open"), "yes"],
    ["is paused while the page speaks before the answer", asked("open", { playing: plays({}) }), "paused"],
  ] as const)("%s", (_, now, wanted) => { expect(listens(now, beside)).toBe(wanted); });

  it("is off without a chat, or if nothing can be written down", () => {
    expect(listens(at({}), { ...beside, chat: false })).toBe("no");
    expect(listens(at({ microphone: "hearing" }), { ...beside, deaf: true })).toBe("no");
  });

  it("listens until the user has heard what is asked of their request, but for a command", () => {
    const now = asked("wording", { reading: undefined, asked: about(true) });
    expect(listens(now, beside)).toBe("yes");
    expect(listens(asked("wording", { reading: undefined, asked: about(false) }), beside)).toBe("paused");
    const command = { key: 1, aloud: true } as Context["command"];
    expect(listens({ ...now, context: { ...now.context, command } }, beside)).toBe("paused");
  });

  it("takes nothing for an answer that is begun while the page speaks", () => {
    expect(began(asked("open")).answers).toBe(id);
    expect(began(asked("open", { playing: plays({}) })).answers).toBeUndefined();
  });

  it("takes what is said over a question for more of the request until that is heard", () => {
    const [heard, asking] = [false, true].map(one => began(asked("being_read", { playing: plays(its), asked: about(one) })));
    expect([heard.over?.id, heard.request]).toEqual([id, undefined]);
    expect([asking.over, asking.request === undefined]).toEqual([undefined, false]);
  });

  it("hears no “stop” over a question if the user wants nothing said over speech to count", () => {
    const now = asked("being_read", { playing: plays(its) });
    expect(mayStop(now, beside)).toBe(true);
    expect(mayStop(now, { uninterrupted: true })).toBe(false);
    expect(listens(now, { ...beside, uninterrupted: true })).toBe("paused");
  });
});
