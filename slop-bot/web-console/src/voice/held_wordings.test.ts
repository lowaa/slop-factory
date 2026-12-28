import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { heardOut, pass } from "../test/voice_clock";

const brief = (words: string): Doubt[] => [{ words, reason: "brief" }];
const merge: Doubt[] = [{ words: "234", reason: "critical" }];

// All that can be said of what is held, by what it is for.
const dropping = ["Dismiss that.", "Dismiss.", "Dismiss it.", "Discard that.", "Discard.", "Discard it.", "Disguard.", "Discarde."];
const newest = [...dropping, "Clear that.", "Delete that."];
const droppingAll = ["Dismiss all.", "Dismiss everything.", "Discard all.", "Discard everything.", "Discard all the"];
const all = [...droppingAll, "Clear all.", "Clear them.", "Delete all of them.", "Get rid of them all."];
const misheard = ["Dismissal.", "dismissal.", "Dismis all.", "Dismiss al.", "Dismiss, Ola.", "Dismissable.", "Dismiss or", "This missile."];
const ending = ["Cancel.", "Cancel that.", "Never mind.", "Forget it."];
const send = ["Send that.", "Send.", "Send it.", "Yes, send that.", "Send the message."];

let b: VoiceBench;
const sent = () => b.chat.sent.map(({ text }) => text);
const held = () => b.state.held.map(({ text }) => text);
const unsent = () => b.state.unsent.map(({ text }) => text);

async function holds(...some: string[]) {
  for (const words of some) await b.utters(words, brief(words)); // oxlint-disable-line no-await-in-loop -- said in turn
}

// The page waits a second for the rest.
async function says(words: string) {
  await b.utters(words);
  await pass(b, 1000);
}

// The agent is on something that was said here, and has turned to it a while ago.
async function works() {
  await b.utters("Fix it.");
  b.chat.update({ working: true, turn: "10" }, [said("10", "Fix it.")]);
  await pass(b, 3000);
}

async function repliesWith(text: string) {
  b.chat.update({ ...idle }, [reply("11", "10", text)]);
  b.sounds();
  await b.settle();
}

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

describe("with something held and nothing else going on", () => {
  beforeEach(() => holds("One.", "Two."));

  it.each([...newest, ...ending])("clears the newest, which can still be sent: %s", async words => {
    await says(words);
    expect([held(), unsent(), sent()]).toEqual([["One."], ["Two."], []]);
    expect(b.announced).toEqual(["Cleared."]);
  });

  it.each([...all, ...misheard])("clears all, which can still be sent: %s", async words => {
    await says(words);
    expect([held(), unsent(), sent()]).toEqual([[], ["One.", "Two."], []]);
  });

  it.each([["Yes.", []], ["Dismiss all.", []], ["Dismissal.", []], ["The last one.", ["One."]], ["Dismiss that.", ["One."]], ["No.", ["One.", "Two."]], ["Cancel.", ["One.", "Two."]]])(
    "asks which is meant by “dismissed”, as both are heard so, and is told: %s", async (answer, left) => {
      await says("Dismissed.");
      expect([b.announced, held()]).toEqual([["Clear all 2?"], ["One.", "Two."]]);
      await heardOut(b);
      await b.utters(answer);
      expect([held(), b.state.command, sent()]).toEqual([left, undefined, []]);
    });

  it("asks again if the answer is no plainer", async () => {
    await says("Dismissed.");
    await heardOut(b);
    await b.utters("Dismissed.");
    expect(b.announced.at(-1)).toBe("I didn’t catch that. Clear all 2? Say “clear”, “keep” or “the last one”. What would you like to do?");
    expect(held()).toEqual(["One.", "Two."]);
  });

  it("needn’t ask if there is only one", async () => {
    await says("Dismiss that.");
    await says("Dismissed.");
    expect([held(), b.state.command]).toEqual([[], undefined]);
  });

  it.each(send)("reads the newest back, and sends it only after a yes: %s", async words => {
    await says(words);
    expect(b.announced).toEqual(["You said: Two. Send it?"]);
    expect([held(), sent()]).toEqual([["One.", "Two."], []]);
    await heardOut(b);
    await pass(b, 1000);
    await b.utters("Yes.");
    expect([held(), sent()]).toEqual([["One."], ["Two."]]);
  });

  it.each([
    "Dismiss that idea and try again.", "Discard that idea and try again.", "Discard all the changes.", "Discard the draft.", "Cancel that meeting.", "Never mind the tests.", "Delete that file.", "Clear all the caches.", "Send it to Ana.", "Forget it and start over.",
    "Dismissal of the case.", "This missile test fails.", "Dismissed as a duplicate.",
  ])("is for the agent if it goes on: %s", async words => {
    await says(words);
    expect([held(), sent()]).toEqual([["One.", "Two."], [words]]);
  });

  it.each([["Cancel.", "The build."], ["Never mind.", "The tests are fine."]])("is for the agent if a pause cut it in two: %s %s", async (first, rest) => {
    await b.utters(first);
    await says(rest);
    expect([held(), sent()]).toEqual([["One.", "Two."], [`${first} ${rest}`]]);
  });

  it("takes “stop” for nothing but silence", async () => {
    await says("Stop.");
    expect([held(), sent(), b.state.notice]).toEqual([["One.", "Two."], [], "Nothing was sent."]);
  });
});

describe("with nothing held", () => {
  it.each([...newest, ...all, ...misheard, "Dismissed.", ...ending.slice(1), ...send])("is for the agent: %s", async words => {
    await says(words);
    expect(sent()).toEqual([words]);
  });

  it("does nothing at “cancel”", async () => {
    await says("Cancel.");
    expect([sent(), b.state.notice]).toEqual([[], "Nothing was sent."]);
  });
});

describe("while the page asks something else", () => {
  beforeEach(async () => {
    await holds("One.", "Two.");
    await b.utters("Merge ticket 234.", merge);
    await heardOut(b);
    await pass(b, 1000);
  });

  it.each([...ending, ...dropping, ...droppingAll, ...misheard, "Dismissed."])("is a no to that: %s", async words => {
    await says(words);
    expect([b.state.question, held(), sent()]).toEqual([undefined, ["One.", "Two."], []]);
  });

  it.each(["Clear that.", "Delete that.", "Clear all.", "Clear them.", "Delete all of them.", "Get rid of them all.", "Send that."])("clears and sends nothing: %s", async words => {
    await says(words);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect([held(), sent()]).toEqual([["One.", "Two."], []]);
  });

  it.each(["Send.", "Send it."])("sends what is asked about, and not what is held: %s", async words => {
    await says(words);
    expect([b.state.question, held(), sent()]).toEqual([undefined, ["One.", "Two."], ["Merge ticket 234."]]);
  });

  it.each([["Clear the held message.", ["One."]], ["Delete all held messages.", []]])("clears if it says outright what it means: %s", async (words, left) => {
    await says(words);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect(held()).toEqual(left);
  });
});

describe.each([
  ["while the agent works", async () => { await holds("One.", "Two."); await works(); }],
  ["while a reply is read", async () => { await holds("One.", "Two."); await works(); await repliesWith("It is fixed."); }],
])("%s", (_, begin) => {
  let before: string[];
  beforeEach(async () => {
    await begin();
    before = sent();
  });

  it("clears nothing at “cancel”", async () => {
    await says("Cancel.");
    expect([held(), sent()]).toEqual([["One.", "Two."], before]);
  });

  it.each(ending.slice(2))("is for the agent: %s", async words => {
    await says(words);
    expect([held(), sent()]).toEqual([["One.", "Two."], [...before, words]]);
  });

  it.each(newest)("clears the newest: %s", async words => {
    await says(words);
    expect([held(), sent()]).toEqual([["One."], before]);
  });

  it.each([...all, ...misheard])("clears all: %s", async words => {
    await says(words);
    expect([held(), sent()]).toEqual([[], before]);
  });

  it.each(send)("reads the newest back: %s", async words => {
    await says(words);
    expect(b.state.command?.ask).toEqual({ kind: "held", held: 2 });
    expect(sent()).toEqual(before);
  });
});

describe("once the agent has asked something", () => {
  beforeEach(async () => {
    await works();
    await repliesWith("Shall I delete the old branches?");
    await b.playsOut();
    await holds("One.", "Two.");
    await pass(b, 3000);
  });

  it.each(["Delete that.", "Clear all.", "Delete all of them.", "Never mind.", "Cancel that.", "Send it.", "Send.", "Yes, send that.", "This missile.", "Dismissed."])("answers that: %s", async words => {
    await says(words);
    expect([held(), sent().slice(1)]).toEqual([["One.", "Two."], [words]]);
  });

  it("sends no “cancel”, nor clears anything", async () => {
    await says("Cancel.");
    expect([held(), sent().slice(1)]).toEqual([["One.", "Two."], []]);
  });

  it("still clears what is held at “dismiss”", async () => {
    await says("Dismiss that.");
    expect([held(), sent().slice(1)]).toEqual([["One."], []]);
  });
});

describe("“cancel” that may be for something else", () => {
  it.each(ending.slice(2))("is asked about just after the agent began work by other means: %s", async words => {
    await holds("One.", "Two.");
    b.chat.update({ working: true, turn: "10" });
    await says(words);
    expect([b.announced, held(), sent()]).toEqual([["You said: Two. Clear it?"], ["One.", "Two."], []]);
  });

  it("is for work that the user has just asked for", async () => {
    await holds("One.");
    await b.utters("Fix it.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix it.")]);
    await says("Never mind.");
    expect([held(), sent()]).toEqual([["One."], ["Fix it.", "Never mind."]]);
  });

  it("is for work that the agent has by other means", async () => {
    await holds("One.");
    b.chat.update({ working: true, turn: "10" });
    await pass(b, 3000);
    await says("Never mind.");
    expect([held(), sent()]).toEqual([["One."], ["Never mind."]]);
  });

  it("is a part of what the user is still saying", async () => {
    await holds("One.");
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Fix the bug.");
    await b.ends();
    await b.written("Never mind.");
    await pass(b, 1000);
    expect([held(), sent()]).toEqual([["One."], ["Fix the bug. Never mind."]]);
  });

  it("is asked about just after the agent’s turn ended", async () => {
    await holds("One.", "Two.");
    b.chat.update({ working: true, turn: "10" });
    b.chat.update({ ...idle });
    await says("Cancel.");
    expect(b.announced).toEqual(["You said: Two. Clear it?"]);
    expect(held()).toEqual(["One.", "Two."]);
    await heardOut(b);
    await pass(b, 1000);
    await b.utters("Yes.");
    expect([held(), unsent(), b.state.command]).toEqual([["One."], ["Two."], undefined]);
  });

  it.each(["No.", "Cancel."])("leaves what is held at %s", async no => {
    await holds("One.");
    b.chat.update({ working: true, turn: "10" });
    b.chat.update({ ...idle });
    await says("Never mind.");
    await heardOut(b);
    await b.utters(no);
    expect([held(), b.state.command, sent()]).toEqual([["One."], undefined, []]);
  });

  it("ends what waits to be sent before what is held", async () => {
    await holds("One.");
    b.chat.answers = [() => new Promise<never>(() => {})];
    await b.utters("Fix it.");
    await says("Cancel.");
    expect(held()).toEqual(["One."]);
  });

  it("clears what is held if the page has just told of it", async () => {
    await holds("One.");
    await pass(b, 3000);
    expect(b.announced).toEqual(["One message wasn’t sent."]);
    b.sounds();
    await says("Cancel.");
    expect([held(), unsent()]).toEqual([[], ["One."]]);
  });
});
