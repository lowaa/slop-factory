import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { heardOut, pass as goBy } from "../test/voice_clock";
import { heldOrder } from "./held_orders";

const brief = (words: string): Doubt[] => [{ words, reason: "brief" }];
const madeUp = (words: string): Doubt[] => [{ words, reason: "made_up" }];
const merge: Doubt[] = [{ words: "234", reason: "critical" }];

const MINUTE = 60_000;

let b: VoiceBench;
const sent = () => b.chat.sent.map(({ text }) => text);
const held = () => b.state.held.map(({ text }) => text);
const unsent = () => b.state.unsent.map(({ text }) => text);

const pass = (ms: number) => goBy(b, ms);

// Something that is held back, and enough of a pause after it.
async function holds(...all: string[]) {
  for (const words of all) await b.utters(words, brief(words)); // oxlint-disable-line no-await-in-loop -- said in turn
}

// A command waits a second for the rest of it.
async function orders(words: string, doubts: Doubt[] = [], levelDb?: number) {
  await b.utters(words, doubts, levelDb);
  await pass(1000);
}

// The page's last words are over, and so is their echo.
async function silence() {
  if (b.state.speaking) await heardOut(b);
  await pass(1000);
}

const told = () => b.announced.filter(text => text.endsWith("sent."));

// "One." is written down only after the user began to say the next thing.
async function arrivesMeanwhile(words: string) {
  await b.starts();
  await b.ends();
  await b.goesOn();
  await b.written("Late.", [], -45);
  expect(held()).toEqual(["One.", "Late."]);
  await b.ends();
  await b.written(words, [], -26);
  await pass(1000);
}

let visible = true;
function show(shown: boolean) {
  visible = shown;
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  visible = true;
  vi.spyOn(document, "hidden", "get").mockImplementation(() => !visible);
  b = new VoiceBench();
  b.renewAfterMs = 60 * MINUTE;
  b.chat.add({ id: "8", title: "Other" });
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("what is said of the words that are held", () => {
  it.each(["Dismiss that.", "dismiss this", "Okay, dismiss that one, please.", "Dismiss the message."])("dismisses the newest: %s", async words => {
    await holds("One.", "Two.");
    await orders(words);
    expect(held()).toEqual(["One."]);
    expect(unsent()).toEqual(["Two."]);
    expect(b.state.announcement).toBe("Cleared.");
    expect(b.announced).toEqual(["Cleared."]);
    expect(sent()).toEqual([]);
  });

  it.each(["Dismiss all.", "Dismiss everything.", "Dismiss all of them."])("dismisses all: %s", async words => {
    await holds("One.", "Two.", "Three.");
    await orders(words);
    expect(held()).toEqual([]);
    expect(unsent()).toEqual(["One.", "Two.", "Three."]);
    expect(b.announced).toEqual(["All 3 cleared."]);
  });

  it("is heeded though it was short", async () => {
    await holds("One.");
    await orders("Dismiss that.", brief("Dismiss that."));
    expect(held()).toEqual([]);
  });

  it.each(["Dismiss that idea and try again.", "Delete that file.", "Don't dismiss that.", "Send that to Ana."])("goes to the agent if it is anything more or less: %s", async words => {
    await holds("One.");
    await orders(words);
    expect(sent()).toEqual([words]);
    expect(held()).toEqual(["One."]);
  });

  it.each(["Dismiss that.", "Dismiss all.", "Send that."])("goes to the agent with nothing held: %s", async words => {
    await orders(words);
    expect(sent()).toEqual([words]);
  });

  it("goes to the agent whole if a pause cut it", async () => {
    await holds("One.");
    await b.utters("Dismiss that.");
    await b.utters("Idea, and try again.");
    await pass(1000);
    expect(sent()).toEqual(["Dismiss that. Idea, and try again."]);
    expect(held()).toEqual(["One."]);
  });

  it("stands apart from a request before it", async () => {
    await holds("One.");
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Run the tests.");
    await b.ends();
    await b.written("Dismiss that.");
    await pass(1000);
    expect(sent()).toEqual(["Run the tests."]);
    expect(held()).toEqual([]);
  });

  it("waits for the page to be done with something else that came up meanwhile", async () => {
    await holds("One.");
    await b.utters("Send that.");
    b.chat.creations = [() => new Promise(() => { /* it is slow */ })];
    b.desk.createChat();
    await pass(1000);
    expect(b.state).toMatchObject({ command: undefined, notice: "Something else is still open. Say it again after that." });
    expect(held()).toEqual(["One."]);
    expect(sent()).toEqual([]);
  });

  it("isn't heeded from someone further away", async () => {
    await b.utters("Run the tests.", [], -26);
    await holds("One.");
    await orders("Dismiss that.", [], -45);
    expect(held()).toEqual(["One.", "Dismiss that."]);
  });

  it.each(["Dismiss that.", "Dismiss all."])("leaves what came after the user began to speak: %s", async words => {
    await b.utters("Run the tests.", [], -26);
    await holds("One.");
    await arrivesMeanwhile(words);
    expect(held()).toEqual(["Late."]);
    expect(unsent()).toEqual(["One."]);
  });

  it("asks about the one that was the newest as the user began to speak", async () => {
    await b.utters("Run the tests.", [], -26);
    await holds("One.");
    await arrivesMeanwhile("Send that.");
    expect(b.announced).toEqual(["You said: One. Send it?"]);
  });

  it.each(["Dismiss that.", "Send that."])("does nothing if that one has gone since: %s", async words => {
    await holds("One.", "Two.");
    await b.starts();
    b.desk.dropHeldWords(b.state.held[1].key);
    await b.ends();
    await b.written(words);
    await pass(1000);
    expect(held()).toEqual(["One."]);
    expect(b.state.command).toBeUndefined();
    expect(b.announced).toEqual(["That one had already gone."]);
  });
});

describe("“Send that”", () => {
  it.each(["Yes.", "Send that.", "Send it."])("reads the newest back, and sends it at %s", async yes => {
    await holds("One.", "Two.");
    await orders("Send that.");
    expect(b.announced).toEqual(["You said: Two. Send it?"]);
    expect(sent()).toEqual([]);
    await heardOut(b);
    await pass(1000);
    await b.utters(yes);
    expect(sent()).toEqual(["Two."]);
    expect(held()).toEqual(["One."]);
    expect(b.state.command).toBeUndefined();
  });

  it.each(["No.", "Dismiss that.", "Cancel."])("puts it away at %s", async no => {
    await holds("One.", "Two.");
    await orders("Send that.");
    await heardOut(b);
    await b.utters(no);
    expect(sent()).toEqual([]);
    expect(held()).toEqual(["One."]);
    expect(unsent()).toEqual(["Two."]);
  });

  it("puts all away at “dismiss all”", async () => {
    await holds("One.", "Two.");
    await orders("Send that.");
    await heardOut(b);
    await b.utters("Dismiss all.");
    expect(held()).toEqual([]);
    expect(b.state.command).toBeUndefined();
  });

  it("takes no echo of the question's end for a yes", async () => {
    await holds("One.");
    await orders("Send that.");
    await heardOut(b);
    await b.utters("Send it.");
    expect(sent()).toEqual([]);
    expect(b.state.command?.ask.kind).toBe("held");
    expect(b.state.notice).toContain("own words");
    expect(b.announced.at(-1)).toMatch(/^That may have been my own voice\. .*Say “send” or “don’t send”/);
    await heardOut(b);
    await b.utters("Send it.");
    expect(sent()).toEqual(["One."]);
  });

  it("takes no yes that may have been misheard", async () => {
    await holds("One.");
    await orders("Send that.");
    await heardOut(b);
    await b.utters("Yes.", [{ words: "Yes", reason: "unclear" }]);
    expect(sent()).toEqual([]);
    expect(b.announced.at(-1)).toBe("That wasn’t clear enough to be sure of. You said: One. Say “send” or “don’t send”. What would you like to do?");
  });

  it("takes no yes that was said before all of it was read", async () => {
    await holds("One.");
    await orders("Send that.");
    b.sounds();
    await b.utters("Yes.");
    expect(sent()).toEqual([]);
    expect(b.state.command?.ask.kind).toBe("held");
  });

  it("carries out what was held if it is a command", async () => {
    await holds("Open the other chat.");
    await orders("Send that.");
    await heardOut(b);
    await b.utters("Yes.");
    expect(b.shown).toEqual(["8"]);
    expect(sent()).toEqual([]);
  });

  it("is over once that one is sent at a tap", async () => {
    await holds("One.");
    await orders("Send that.");
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.state.command).toBeUndefined();
    expect(sent()).toEqual(["One."]);
  });

  it("is an answer to the agent as “send it”, if it just asked", async () => {
    b.chat.update({}, [reply("3", "1", "Shall I send the report?")]);
    await holds("One.");
    await orders("Send it.");
    expect(sent()).toEqual(["Send it."]);
  });

  it("is meant for what is held as “send it”, if it didn't", async () => {
    await holds("One.");
    await orders("Send it.");
    expect(b.announced).toEqual(["You said: One. Send it?"]);
  });
});

describe("with a question open", () => {
  beforeEach(async () => {
    await holds("One.", "Two.");
    await b.utters("Merge ticket 234.", merge);
    await heardOut(b);
  });

  it.each(["Dismiss that.", "Dismiss all.", "Discard that.", "Discard."])("is a no to it, and clears nothing: %s", async words => {
    await b.utters(words);
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(held()).toEqual(["One.", "Two."]);
    expect(sent()).toEqual([]);
  });

  it("sends neither at “send that”, which may mean either", async () => {
    await b.utters("Send that.");
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect(held()).toEqual(["One.", "Two."]);
    expect(sent()).toEqual([]);
    expect(b.state.notice).toContain("Say “send”, “discard”");
  });

  it("takes “send it” for its answer", async () => {
    await pass(1000);
    await b.utters("Send it.");
    expect(sent()).toEqual(["Merge ticket 234."]);
    expect(held()).toEqual(["One.", "Two."]);
  });

  it.each([["Dismiss the held message.", ["One."]], ["Dismiss all held messages.", []]])("clears if it says outright what it means: %s", async (words, left) => {
    await b.utters(words);
    expect(held()).toEqual(left);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    await heardOut(b);
    await b.utters("Yes.");
    expect(sent()).toEqual(["Merge ticket 234."]);
  });
});

describe("the page's own voice", () => {
  it.each(["One message wasn't sent.", "1 message wasn't sent", "Message was sent."])("isn't sent, held or obeyed: %s", async words => {
    await holds("One.");
    await pass(3000);
    expect(b.announced).toEqual(["One message wasn’t sent."]);
    b.sounds();
    await orders(words);
    await orders(words, brief(words));
    expect(sent()).toEqual([]);
    expect(held()).toEqual(["One."]);
  });

  it("is still known just after it has ended, and not for long", async () => {
    await holds("One.");
    await pass(3000);
    b.sounds();
    await b.endsQuestion();
    await orders("One message wasn't sent.");
    expect(sent()).toEqual([]);
    await pass(1000);
    await orders("One message wasn't sent.");
    expect(sent()).toEqual(["One message wasn't sent."]);
  });

  it("gives no orders in a reply", async () => {
    await b.utters("How do I clear them?");
    await holds("One.");
    b.chat.update({}, [said("10", "How do I clear them?"), reply("11", "10", "Say dismiss that, or dismiss all.")]);
    b.sounds();
    await orders("Dismiss all.");
    await orders("Or that.", brief("Or that."));
    expect(held()).toEqual(["One."]);
    expect(sent()).toEqual(["How do I clear them?"]);
  });

  it("isn’t taken for how loud the user is", async () => {
    await b.utters("Fix the bug.", [], -30);
    await holds("One.");
    await pass(3000);
    expect(told()).toHaveLength(1);
    for (let i = 0; i < 9; i++) await b.utters("One message wasn’t sent.", [], 0); // oxlint-disable-line no-await-in-loop -- said in turn
    await b.utters("Then test it.", [], -30);
    expect(b.chat.sent.map(({ text }) => text)).toEqual(["Fix the bug.", "Then test it."]);
  });

  it("doesn't keep the user from answering in a reply's own words", async () => {
    await b.utters("What now?");
    b.chat.update({}, [said("10", "What now?"), reply("11", "10", "I can run the tests or stop here.")]);
    b.sounds();
    await b.utters("Run the tests.");
    expect(sent()).toEqual(["What now?", "Run the tests."]);
  });

  it("confirms in words that are no order", async () => {
    await holds("One.", "Two.");
    await orders("Dismiss that.");
    b.sounds();
    await orders("Cleared.");
    await orders("Clear.", brief("Clear."));
    expect(held()).toEqual(["One."]);
    expect(sent()).toEqual([]);
    for (const words of ["Cleared.", "All 3 cleared.", "One message wasn’t sent.", "That one had already gone."]) expect(heldOrder(words)).toBeUndefined();
  });

  it.each(["Cleared.", "All 3 cleared.", "One message wasn’t sent.", "That one had already gone."])("obeys nothing that the page itself says: %s", async words => {
    await holds("One.", "Two.");
    await pass(2000);
    await orders(words);
    expect(b.state.held.slice(0, 2).map(({ text }) => text)).toEqual(["One.", "Two."]);
    expect(b.state.command).toBeUndefined();
  });
});

describe("what is left there", () => {
  it("goes to the unsent after two minutes, each by itself", async () => {
    await holds("One.");
    await pass(MINUTE);
    await holds("Two.");
    await pass(MINUTE - 1);
    expect(held()).toEqual(["One.", "Two."]);
    await pass(1);
    expect(held()).toEqual(["Two."]);
    expect(unsent()).toEqual(["One."]);
    await pass(MINUTE);
    expect(unsent()).toEqual(["One.", "Two."]);
    expect(sent()).toEqual([]);
  });

  it.each([
    ["all are shown", (on: boolean) => b.desk.showHeld(on)],
    ["the page shows something else", (on: boolean) => b.desk.setAway(on)],
    ["the page is hidden", (on: boolean) => show(!on)],
  ])("stays while %s, and has the whole time again after that", async (_, rest) => {
    await holds("One.");
    await pass(MINUTE);
    rest(true);
    await pass(10 * MINUTE);
    expect(held()).toEqual(["One."]);
    rest(false);
    await pass(2 * MINUTE - 1);
    expect(held()).toEqual(["One."]);
    await pass(1);
    expect(held()).toEqual([]);
  });

  it("stays though the list is closed, if nobody sees the page", async () => {
    await holds("One.");
    b.desk.showHeld(true);
    show(false);
    b.desk.showHeld(false);
    await pass(10 * MINUTE);
    expect(held()).toEqual(["One."]);
  });

  it("stays while one is asked about", async () => {
    await holds("One.", "Two.");
    await orders("Send that.");
    await heardOut(b);
    await pass(10 * MINUTE);
    expect(held()).toEqual(["One.", "Two."]);
    await b.utters("No.");
    await pass(2 * MINUTE);
    expect(held()).toEqual([]);
  });

  it("goes to the unsent when there is no more room, or the user goes elsewhere", async () => {
    await holds("One.", "Two.", "Three.", "Four.", "Five.", "Six.", "Seven.", "Eight.", "Nine.");
    expect(unsent()).toEqual(["One."]);
    b.desk.select("8");
    await b.settle();
    expect(held()).toEqual([]);
    expect(unsent()).toHaveLength(9);
  });

  it("is sent to where it was said, from anywhere", async () => {
    await holds("One.");
    b.desk.select("8");
    await b.settle();
    b.desk.sendHeld(b.state.unsent[0].key);
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "One." }]);
    expect(unsent()).toEqual([]);
  });

  it("stays there if it is a command to the page, said elsewhere", async () => {
    await holds("Which chat is this?");
    b.desk.select("8");
    await b.settle();
    b.desk.sendHeld(b.state.unsent[0].key);
    await b.settle();
    expect(unsent()).toEqual(["Which chat is this?"]);
    expect(b.state.notice).toContain("Go there to send it");
  });

  it("is only the last twenty", async () => {
    for (let i = 1; i <= 25; i++) {
      await holds(`Word ${i}.`); // oxlint-disable-line no-await-in-loop -- said in turn
      b.desk.dropHeldWords(b.state.held[0].key);
    }
    expect(unsent()).toHaveLength(20);
    expect(unsent()[0]).toBe("Word 6.");
  });
});

describe("“One message wasn't sent”", () => {
  it("is said once it is quiet, and not again for the next", async () => {
    await holds("One.");
    await pass(2999);
    expect(told()).toEqual([]);
    await pass(1);
    expect(told()).toEqual(["One message wasn’t sent."]);
    await silence();
    await holds("Two.");
    await pass(MINUTE);
    expect(told()).toHaveLength(1);
  });

  it("is said again once the user has done something about it", async () => {
    await holds("One.");
    await pass(3000);
    await silence();
    await orders("Dismiss that.");
    await silence();
    await holds("Two.");
    await pass(3000);
    expect(told()).toHaveLength(2);
  });

  it("is said again once the user has asked something with nothing there", async () => {
    await holds("One.");
    await pass(3000);
    await silence();
    await pass(2 * MINUTE);
    await orders("Which chat is this?");
    await silence();
    await holds("Two.");
    await pass(3000);
    expect(told()).toHaveLength(2);
  });

  it("isn't said again for what the user asked before they came to this chat", async () => {
    await holds("One.");
    await pass(3000);
    await silence();
    await b.starts();
    await b.ends();
    b.desk.select("8");
    await b.settle();
    await heardOut(b);
    await b.written("Run the tests.");
    b.desk.forget(b.state.question!.key);
    if (b.state.speaking) await heardOut(b);
    await holds("Two.");
    expect([b.state.question, b.state.speaking, held()]).toEqual([undefined, false, ["Two."]]);
    await pass(3000);
    expect(told()).toHaveLength(1);
  });

  it("isn't said of the others there once the user has done something about one", async () => {
    await holds("One.");
    await pass(3000);
    await silence();
    await holds("Two.", "Three.");
    await orders("Dismiss that.");
    await silence();
    await pass(MINUTE);
    expect(told()).toHaveLength(1);
  });

  it("isn't said again as one after the other is left there", async () => {
    await holds("One.");
    await pass(3000);
    await silence();
    await pass(2 * MINUTE);
    await holds("Two.");
    await pass(MINUTE);
    expect(told()).toHaveLength(1);
    await b.utters("Run the tests.");
    expect(sent()).toEqual(["Run the tests."]);
  });

  it("counts them", async () => {
    await holds("One.", "Two.");
    await pass(3000);
    expect(told()).toEqual(["2 messages weren’t sent."]);
  });

  it.each([["Thank you.", madeUp("Thank you.")], ["Mm.", brief("Mm.")], ["Start talking.", []]])("isn't said of %s", async (words, doubts) => {
    await b.utters(words, doubts);
    await pass(MINUTE);
    expect(held()).toEqual([words]);
    expect(told()).toEqual([]);
  });

  it("waits for the user to finish, and for a reply to end", async () => {
    await b.utters("Run the tests.");
    await holds("One.");
    await b.starts();
    await pass(MINUTE);
    expect(told()).toEqual([]);
    await b.ends();
    await pass(10_000);
    expect(told()).toEqual([]);
    await b.written("");
    b.chat.update({ ...idle }, [said("10", "Run the tests."), reply("11", "10", "Done.")]);
    const playbackId = b.sounds();
    expect(b.spoken).toEqual(["Done."]);
    await pass(30_000);
    expect(told()).toEqual([]);
    await b.finishes(playbackId);
    await pass(3000);
    expect(told()).toHaveLength(1);
  });

  it("isn't said in quiet hours", async () => {
    b.desk.personalise({ quietHours: "11:00-13:00" });
    await holds("One.");
    await pass(MINUTE);
    expect(told()).toEqual([]);
    b.desk.personalise({ quietHours: "" });
    await pass(3000);
    expect(told()).toHaveLength(1);
  });

  it("leaves what is confirmed in quiet hours on screen", async () => {
    b.desk.personalise({ quietHours: "11:00-13:00" });
    await holds("One.");
    await orders("Dismiss that.");
    expect(b.announced).toEqual([]);
    expect(b.state.announcement).toBe("Cleared.");
  });

  it("isn't said once it was dismissed", async () => {
    await holds("One.");
    b.desk.dropHeldWords(b.state.held[0].key);
    await pass(MINUTE);
    expect(told()).toEqual([]);
  });

  it("isn't said once one of several was dismissed", async () => {
    await holds("One.", "Two.");
    b.desk.dropHeldWords(b.state.held[1].key);
    await pass(MINUTE);
    expect(held()).toEqual(["One."]);
    expect(told()).toEqual([]);
  });

  it("isn't said without hands-free", async () => {
    await holds("One.");
    b.desk.endHandsFree();
    await b.connect();
    await pass(MINUTE);
    expect(told()).toEqual([]);
  });
});
