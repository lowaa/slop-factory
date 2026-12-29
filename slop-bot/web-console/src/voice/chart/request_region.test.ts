import type { Doubt } from "@slop-factory/voice";
import { describe, expect, it } from "vitest";
import type { Utterance } from "../outbox";
import { SpokenRequest, type Words } from "../spoken_request";
import { deskChart, type Context, type Event } from "./desk_chart";
import type { Said } from "./microphone_region";
import { openId } from "./question_region";
import type { Asked } from "./request_region";

const chat = { id: "7", title: "Garden" };
const request = new SpokenRequest(chat);
const doubt = (reason: Doubt["reason"]): Partial<Utterance> => ({ doubts: [{ words: "", reason }] });
const says = (text: string, more: Partial<Utterance> = {}): Utterance => ({ chat, text, doubts: [], spoken: { input: "hands_free", at: 0 }, ...more });
const asked = (how: Partial<Asked> = {}): Asked => ({ request, saying: 0, parts: [], asking: false, ...how });

type At = ReturnType<typeof deskChart.begin>["at"];
function after(event: Event, context: Partial<Context> = {}, at: Partial<At> = {}) {
  const begun = deskChart.begin();
  const { snapshot, effects } = deskChart.next({ at: { ...begun.at, ...at }, context: { ...begun.context, ...context } }, event);
  return { ...snapshot, does: effects.map(effect => effect.do), effects };
}

describe("all of a request that belongs together", () => {
  const takenUp = (words: Utterance, how: Partial<Extract<Event, { type: "TAKEN_UP" }>> = {}) =>
    after({ type: "TAKEN_UP", words: { ...words, request }, said: { chat, request, turn: "10" }, last: true, asked: false, choosing: false, ...how }, { asked: asked() }, { request: "said" });
  const again: Partial<Extract<Event, { type: "TAKEN_UP" }>> = { said: { chat, request, repeats: true } };

  it.each([
    ["is obeyed", says("Fix the bug."), {}, ["obey"], undefined],
    ["has the page silent, and waits, if it may be “stop”", says("Start."), {}, ["stop_speaking", "wait_for_more"], "stop"],
    ["is that before it is too brief to be sure of", says("Start.", doubt("brief")), {}, ["stop_speaking", "wait_for_more"], "stop"],
    ["waits if it is about what is held", says("Send it.", { held: 3 }), {}, ["wait_for_more"], "order"],
    ["is about what is held though it is brief", says("Dismiss that.", { held: 3, ...doubt("brief") }), {}, ["wait_for_more"], "order"],
    ["is only the last answer again if it may be either", says("Send it.", { held: 3 }), again, ["answered", "hold"], undefined],
    ["answers the agent instead, if it has just asked", says("Send it.", { held: 3 }), { asked: true }, ["obey"], undefined],
    ["is about what is held whatever the agent asked, if it can be nothing else", says("Dismiss that.", { held: 3 }), { asked: true }, ["wait_for_more"], "order"],
    ["may be what a chat is called if it is brief", says("Kitchen.", doubt("brief")), {}, ["name_or_hold"], undefined],
    ["is held if it may be made up", says("Bye.", doubt("made_up")), {}, ["hold"], undefined],
    ["is held if it may be the last answer again, which it then may be once more", says("Yes."), again, ["answered", "hold"], undefined],
    ["isn’t the last answer again if it says more", says("Fix the bug."), again, ["obey"], undefined],
    ["is held if it chooses a chat, and the page asks none", says("The second one."), { choosing: true }, ["hold"], undefined],
    ["is for the agent if it chooses anything else", says("The second one."), {}, ["obey"], undefined],
    ["waits if it may be half a command", says("Switch to"), {}, ["wait_for_more"], "command"],
    ["doesn’t wait if more has come already", says("Switch to"), { last: false }, ["obey"], undefined],
  ] as const)("%s", (...[, words, how, does, waits]) => {
    const { does: done, context, at } = takenUp(words, how);
    expect(done).toEqual(does);
    expect(context.asked!.rest?.why).toBe(waits);
    expect(at.request).toBe(waits ? "may_go_on" : "said");
  });

  it("has what already waits dealt with, before it waits itself", () => {
    const start = says("Start.");
    const { effects, context } = after(
      { type: "TAKEN_UP", words: { ...says("Dismiss that.", { held: 3 }), request }, said: { chat, request }, last: true, asked: false, choosing: false },
      { asked: asked({ rest: { words: start, why: "stop", turn: "10" } }) }, { request: "may_go_on" },
    );
    expect(effects).toEqual([{ do: "hold", words: start, why: "stop", turn: "10" }, { do: "wait_for_more", request }]);
    expect(context.asked!.rest).toMatchObject({ words: { text: "Dismiss that." }, why: "order" });
  });

  it("is held for the reason that there is, with the turn that ran", () => {
    expect(takenUp(says("Bye.", doubt("made_up"))).effects).toMatchObject([{ why: "made_up", turn: "10" }]);
    expect(takenUp(says("The second one."), { choosing: true }).effects).toMatchObject([{ why: "choice", turn: "10" }]);
    expect(takenUp(says("No."), again).effects).toMatchObject([{ do: "answered" }, { why: "repeated" }]);
  });
});

const over = (words: Utterance, why: "stop" | "order" | "command") =>
  after({ type: "NO_MORE", request }, { asked: asked({ rest: { words, why, turn: "10" } }) }, { request: "may_go_on" });

describe("what waited for more", () => {
  it("goes with the chat, and is forgotten", () => {
    const rest = { words: says("Start."), why: "stop" as const };
    const left = new SpokenRequest(chat);
    const { does, context } = after({ type: "GONE_ELSEWHERE" }, { asked: asked({ rest }), earlier: [asked({ request: left, saying: 1, rest })] }, { request: "may_go_on" });
    expect(does).toEqual(["stop_waiting", "stop_waiting"]);
    expect(context.earlier).toEqual([asked({ request: left, saying: 1 })]);
    expect(context.undone).toEqual([]);
  });

  it.each([
    ["a new name", says("Call this chat Garden."), true],
    ["the start of a new name", says("Rename this chat to"), true],
    ["what was said after a switch", says("Switch to long job. Check the tests.", { joined: true }), true],
    ["no switch by itself", says("Switch to long job."), false],
    ["nor the start of one", says("Switch to the"), false],
  ])("leaves the user to be told of %s", (_, words, owed) => {
    const { context } = after({ type: "GONE_ELSEWHERE" }, { asked: asked({ rest: { words, why: "command" } }) }, { request: "may_go_on" });
    expect(context.undone).toEqual(owed ? [{ words, moved: true }] : []);
  });

  it.each([
    ["is held if it may have been “stop”", says("Start."), "stop", { do: "hold", why: "stop", turn: "10" }],
    ["is done to what is held", says("Dismiss that.", { held: 3 }), "order", { do: "obey_about_held" }],
    ["is obeyed if it is a command by itself", says("Move to the garden."), "command", { do: "obey", read: false }],
    ["is only told of if it is half of one", says("Switch to"), "command", { do: "notice", text: expect.stringContaining("“Switch to” sounded unfinished") as string }],
  ] as const)("%s", (_, words, why, effect) => {
    const { effects, at, context } = over(words, why);
    expect(effects).toMatchObject([effect]);
    expect([at.request, context.asked!.rest]).toEqual(["said", undefined]);
  });

  it("is a part of what the user goes on with, after what comes back unsent", () => {
    const rest = { words: says("Switch to"), why: "command" as const };
    const on = after({ type: "GOES_ON", request }, { asked: asked({ rest, asking: true }) }, { request: "may_go_on" });
    expect(on.does).toEqual(["stop_waiting", "take_back"]);
    expect(on.context.asked).toEqual(asked({ saying: 1, parts: [rest.words] }));
    const { context } = deskChart.next(on, { type: "UNSENT", request, words: [says("Fix the bug.")] }).snapshot;
    expect(context.asked!.parts.map(({ text }) => text)).toEqual(["Fix the bug.", "Switch to"]);
  });
});

describe("an utterance, now that it is written down", () => {
  const written = (said: Partial<Said>, words: Utterance, how: Partial<Extract<Event, { type: "WRITTEN" }>> = {}, context: Partial<Context> = {}) =>
    after({ type: "WRITTEN", said: { chat, ...said }, words, own: false, ...how }, context, { microphone: words.spoken?.input === "hands_free" ? "hands_free" : "idle" });
  const command = { key: 1, chat, text: "", doubts: [], ask: { kind: "which", name: "chat", more: false, choices: [{ id: "1", title: "Kitchen", scope: { kind: "global", target: "" } }] }, aloud: true } as unknown as Context["command"];
  const byButton = { spoken: { input: "push_to_talk", at: 0 } } as const;

  it.each([
    ["is the request’s", { request }, says("Fix the bug."), {}, ["went_on"]],
    ["is obeyed at once by the button", {}, says("Fix the bug.", byButton), {}, ["obey"]],
    ["is dropped if it is the page’s own voice", { request }, says("Cancel the turn."), { own: true }, ["went_on"]],
    ["is held if it isn’t the user’s to act on, whatever it says", { request }, says("Cancel the turn."), { stray: "distant" }, ["hold", "went_on"]],
    ["ends the turn", { request }, says("Cancel the turn."), {}, ["cancel_spoken", "went_on"]],
    ["has the page silent", { request }, says("Stop."), {}, ["stop_speaking", "notice", "went_on"]],
    ["is for the agent if it wants more of nothing", { request }, says("More detail."), {}, ["went_on"]],
    ["is nothing without words, hands-free", { request }, says(""), {}, ["went_on"]],
    ["answers", { answers: "q" }, says("Yes."), {}, ["give_answer"]],
    ["answers nothing if it is the question’s own yes", { answers: "q" }, says("Yes."), { own: true }, ["doubt_answer"]],
    ["answers nothing if it is too brief", { answers: "q" }, says("Yes.", doubt("brief")), {}, ["doubt_answer"]],
    ["answers by the button however brief it is", { answers: "q" }, says("Yes.", { ...byButton, ...doubt("brief") }), {}, ["give_answer"]],
    ["answers nothing without words, hands-free", { answers: "q" }, says(""), {}, []],
    ["is told of without words, by the button", { answers: "q" }, says("", byButton), {}, ["give_answer"]],
    ["has a question read again that it talked over", { over: { id: "q", reading: 1 } }, says("Yes."), {}, ["talked_over", "notice"]],
  ] as const)("%s", (...[, said, words, how, does]) => { expect(written(said, words, how).does).toEqual(does); });

  it("is sure of the button’s own word sooner, but not of what the page said too", () => {
    const question = { key: 1, why: "doubts" as const, chat, text: "Merge ticket 47", doubts: [], aloud: true };
    const send = (sure: boolean, echo?: boolean) => written({ answers: "q" }, says("Send.", { ...doubt("unclear"), sure }), { echo }, { question }).effects;
    expect(send(true)).toEqual([expect.objectContaining({ do: "give_answer", doubts: [] })]);
    const doubted = [expect.objectContaining({ do: "give_answer", doubts: [expect.objectContaining({ reason: "unclear" })] })];
    expect(send(false)).toEqual(doubted);
    expect(send(true, true)).toEqual(doubted);
  });

  it("says more of the reply read last, in this chat alone", () => {
    const heard = { told: ["19", "20"], visit: { id: "7" } };
    expect(written({ request }, says("More detail."), {}, heard).effects[0]).toEqual({ do: "read_more", message: "20" });
    expect(written({ request, chat: { id: "8", title: "Cellar" } }, says("More detail."), {}, heard).does).toEqual(["went_on"]);
  });

  it("says that nothing was heard by the button", () => {
    expect(written({}, says("", byButton)).effects[0]).toMatchObject({ do: "notice", text: expect.stringContaining("No words were heard") as string });
  });

  it("chooses a chat on offer, however brief it is", () => {
    expect(written({ answers: "q" }, says("Kitchen.", doubt("brief")), {}, { command }).does).toEqual(["give_answer"]);
    expect(written({ answers: "q" }, says("Kitchen.", doubt("brief")), { stray: "distant" }, { command }).does).toEqual(["doubt_answer"]);
  });

  it("says what counts over a question that is still open, but not to a noise", () => {
    const said = { over: { id: openId({ command })!, reading: 1 } };
    expect(written(said, says("Yes."), {}, { command }).does).toEqual(["talked_over", "notice"]);
    expect(written(said, says(""), {}, { command }).does).toEqual(["talked_over"]);
    expect(written(said, says("Stop."), {}, { command }).does).toEqual(["stop_speaking", "give_answer"]);
  });

  it("says what came of words over a question that is gone, or is another by now", () => {
    const said = { over: { id: "gone", reading: 1 } };
    for (const context of [{}, { command }]) {
      expect(written(said, says("And test it."), {}, context).effects).toEqual([
        { do: "talked_over", over: said.over }, { do: "notice", text: "You said “And test it.” while a question was read, so it wasn’t sent.", too: true },
      ]);
      expect(written(said, says("Stop."), {}, context).effects).toEqual([{ do: "notice", text: expect.stringContaining("already settled") as string }]);
      expect(written(said, says("Merge ticket 47"), { own: true }, context).does).toEqual(["talked_over"]);
      expect(written(said, says(""), {}, context).does).toEqual(["talked_over"]);
    }
  });

  it.each([
    ["Cancel the turn.", undefined], ["Cancel.", undefined], ["Cancel that.", undefined], ["Cancel, cancel.", undefined],
  ])("ends the turn that ran at %s, unless there is a doubt", (text, why) => {
    const cancels = (said: Partial<Said>, words = says(text), how = {}) => written({ request, turn: "10", ...said }, words, how).effects[0];
    expect(cancels({})).toMatchObject({ do: "cancel_spoken", said: { turn: "10" }, why });
    expect(cancels({}, says(text, doubt("unclear")))).toMatchObject({ why: "misheard" });
    expect(cancels({}, says(text, doubt("brief")))).toMatchObject({ why: "misheard" });
    expect(cancels({ recent: true })).toMatchObject({ why: "just_began" });
    expect(cancels({}, says(text), { echo: true })).toMatchObject({ why: "echo" });
    expect(cancels({ own: true })).toMatchObject({ why: text === "Cancel the turn." ? undefined : "other" });
  });

  it("is no more than silence at a short “cancel” with no turn to end", () => {
    expect(written({ request }, says("Cancel.")).does).toEqual(["stop_speaking", "notice", "went_on"]);
    expect(written({ request }, says("Cancel that.")).does).toEqual(["went_on"]);
  });
});

const sent = (words: Utterance, context: Partial<Context> = {}) => after({ type: "SENT_ANYWAY", said: { chat }, words }, context).effects;

const wentOn = (parts: Utterance[], saying = 1, context: Partial<Context> = {}) =>
  after({ type: "WENT_ON", said: { chat, request }, words: says("Then test it.") }, { asked: asked({ saying, parts }), ...context }, { request: "being_said" });

describe("an utterance that is over", () => {
  it("has all of its request dealt with, each command apart, of which only one is the last", () => {
    expect(wentOn([says("Fix the bug."), says("Go to the chat for ticket 7.")]).effects).toMatchObject([
      { do: "take_up", words: { text: "Fix the bug." }, last: false }, { do: "take_up", words: { text: "Go to the chat for ticket 7." }, last: false },
      { do: "take_up", words: { text: "Then test it." }, last: true }, { do: "say_held" },
    ]);
  });

  it("has nothing done while more is being said", () => {
    const { does, context, at } = wentOn([says("Fix the bug.")], 2);
    expect([does, at.request, context.asked!.saying]).toEqual([[], "being_said", 1]);
    expect(context.asked!.parts.map(({ text }) => text)).toEqual(["Fix the bug.", "Then test it."]);
  });

  it("leaves nothing of a request that the user had heard back on", () => {
    expect(wentOn([], 0, { asked: undefined, earlier: [asked({ saying: 1 })] }).context.earlier).toEqual([]);
  });
});

describe("what is sent after all", () => {
  it("is more of a request only as long as nothing was heard back on it", () => {
    expect(sent(says("Fix the bug.", { request }), { asked: asked() })).toMatchObject([{ do: "obey", read: true, words: { request } }]);
    expect(sent(says("Fix the bug.", { request }))).toMatchObject([{ do: "obey", read: true, words: { request: undefined } }]);
  });

  it("is still an order to the page if it is one", () => {
    expect(sent(says("Cancel the turn.", { request }))).toEqual([{ do: "cancel_spoken", said: { chat }, why: undefined }]);
  });
});

const hears = { microphone: "hands_free", link: "connected", request: "said" } as const;
const heard = (source: Words["source"]) => after({ type: "ALOUD", words: { text: "", source, request } }, { asked: asked({ asking: true }) }, hears);

describe("a question about a request", () => {
  const question = { key: 1, why: "doubts" as const, chat, text: "Merge ticket 47", doubts: [], aloud: true };
  const about = (context: Partial<Context> = {}, at: Partial<At> = {}, quiet = false) =>
    after({ type: "ASKED_ABOUT", request, quiet }, { asked: asked({ asking: true }), question, ...context }, { ...hears, ...at }).context.asked!.asking;

  it("lets the user go on until they hear it, if they will", () => {
    expect(about()).toBe(true);
    expect(about({ question: { ...question, aloud: false } })).toBe(false);
    expect(about({}, { microphone: "idle" })).toBe(false);
    expect(about({}, { link: "dialling" })).toBe(false);
    expect(about({}, {}, true)).toBe(false);
  });

  it("is to be answered first once it is heard, which a reply isn’t", () => {
    expect([heard("announcement").context.asked!.asking, heard("announcement").does]).toEqual([false, []]);
    expect([heard("reply").context.asked, heard("reply").does]).toEqual([undefined, []]);
  });
});
