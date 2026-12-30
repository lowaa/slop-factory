import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceBench } from "../test/voice";
import { heardOut, pass } from "../test/voice_clock";
import { asked, asksOf } from "../test/voice_questions";
import { openQuestion } from "./desk";

let b: VoiceBench;
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

const doubt = (reason: Doubt["reason"], words = ""): Doubt[] => [{ words, reason }];
const done = () => ({ open: openQuestion(b.state), held: b.state.held, unsent: b.state.unsent, sent: b.chat.sent.length, shown: b.shown.length, cancelled: b.chat.cancelled, created: b.chat.created });
const last = () => b.announced.at(-1)!;

describe.each(Object.entries({
  "words in doubt": /whether to send a message\. You said: Merge ticket 234\. That can be hard to undo, so I check that 234 is right\./,
  "words for another chat": /You said: Run the tests\. That was to Review component, and you have opened another/,
  "a command in doubt": /You said: Switch to the planning chat\. I take that as: .*I’m not sure that I heard “planning” right\./,
  "which of several chats": /which conversation to go to\. You said: Open the slop chat\. .*First, Slop Voice planning\. Second, Slop Factory review\./,
  "which chat of the list": /which conversation to go to\. You said: Switch chats\. First, /,
  "chats that come close": /None is called teas\. The closest: First, Tea\. Second, Team\./,
  "no chat for that ticket": /whether to make a new conversation\. .*There is none for ticket 240 yet\./,
  "whether to send what is held": /something that I held back\. You said: So\. I wasn’t sure that you meant it/,
  "whether to clear one that is held": /whether to clear a message that wasn’t sent\. You said: Then\./,
  "whether to clear all that is held": /whether to clear 2 messages that weren’t sent\. The last is: So\./,
  "whether to cancel the turn": /whether to end the agent’s turn\. I may have misheard you\./,
}))("asked about %s", (kind, about) => {
  it("says what it waits for, why, and what can be said, as often as it is asked", async () => {
    expect(Object.keys(asked)).toContain(kind);
    await asksOf(b, kind);
    const before = done();
    for (const words of ["What are we stuck on?", "Help.", "What was that?", "What can I say?", "I can’t see the screen."]) {
      /* oxlint-disable no-await-in-loop -- said in turn */
      const { length } = b.announced;
      // A word alone is too short for Slop Voice to be sure of.
      await b.utters(words, words === "Help." ? doubt("brief", words) : []);
      const help = b.announced.slice(length).join(" ");
      expect(help).toMatch(about);
      expect(help).toMatch(/Say .*“.*What would you like to do\?$/);
      expect(done()).toEqual(before);
      await heardAll();
      /* oxlint-enable no-await-in-loop */
    }
  });

  it("doesn't take the end of its own help for an answer", async () => {
    await asksOf(b, kind);
    const before = done();
    await b.utters("Help.");
    await heardAll();
    await b.utters("What would you like to do?");
    expect(done()).toEqual(before);
  });

  it("is silent at “stop”, which drops the question as it does while that is read", async () => {
    await asksOf(b, kind);
    await b.utters("Help.");
    const { length } = b.stream.sent;
    b.sounds();
    await b.utters("Stop.");
    expect(b.stream.kinds().slice(length)).toContain("stop_playback");
    expect(openQuestion(b.state)).toBeUndefined();
    expect(b.chat.cancelled).toEqual([]);
  });
});

// What is longer than one announcement is read in parts.
async function heardAll() {
  const asks = b.stream.sent.flatMap(m => m.kind === "speak" ? [m.playbackId] : []);
  b.sounds();
  for (const id of asks) await b.finishes(id); // oxlint-disable-line no-await-in-loop -- one after another
  await heardOut(b);
}

it("has every kind of question above", () => {
  expect(Object.keys(asked)).toHaveLength(11);
});

const sent = () => b.chat.sent.map(({ text }) => text);

describe("with words in doubt", () => {
  beforeEach(() => asksOf(b, "words in doubt"));

  it("still takes the answer after help", async () => {
    await b.utters("What’s the question?");
    await heardAll();
    await b.utters("Send.");
    expect(sent()).toEqual(["Merge ticket 234."]);
  });

  it.each(["Send.", "Discard.", "Yes."])("isn't answered by its own help, which reads out what can be said: %s", async words => {
    await b.utters("Help.");
    b.sounds();
    await b.utters(words);
    expect(sent()).toEqual([]);
    expect(b.state.question).toBeDefined();
  });

  it("takes “send” right after its help, as that ends with other words", async () => {
    await b.utters("Help.");
    await heardAll();
    await b.utters("Send.", doubt("brief", "Send."), undefined, 480);
    expect(sent()).toEqual(["Merge ticket 234."]);
  });

  it("helps in quiet hours, as it was asked to", async () => {
    b.desk.personalise({ quietHours: "00:00-23:59" });
    await b.utters("Help.");
    expect(last()).toContain("What would you like to do?");
  });

  it("takes help that may have been misheard for no answer", async () => {
    await b.utters("Help.", doubt("unclear", "Help"));
    expect(b.announced.slice(1).join(" ")).toMatch(/^I’m waiting to hear/);
    expect(sent()).toEqual([]);
  });

  it.each(["Discard.", "Discard that.", "Discard it, please.", "Discard this.", "Discard all.", "Dismiss.", "Dismiss that.", "Dismiss it, please.", "Dismiss this.", "Dismiss all."])("is dropped at %s", async words => {
    await b.utters(words, [...doubt("brief", words), ...doubt("unclear", words)], undefined, 480);
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(sent()).toEqual([]);
  });

  it("takes a brief “send” only if it was heard clearly and was more than a click", async () => {
    await b.utters("Send.", [...doubt("brief", "Send."), ...doubt("unclear", "Send")], undefined, 480);
    expect(last()).toMatch(/^That wasn’t clear enough to be sure of\./);
    expect(b.state.notice).toMatch(/^That wasn’t clear enough/);
    await heardAll();
    await b.utters("Send.", doubt("brief", "Send."), undefined, 200);
    expect(last()).toMatch(/^That was too short to be sure of\./);
    expect(sent()).toEqual([]);
    await heardAll();
    await b.utters("Send.", doubt("brief", "Send."), undefined, 480);
    expect(sent()).toEqual(["Merge ticket 234."]);
  });

  const unsure = [...doubt("brief", "Send."), ...doubt("unclear", "Send")];

  it.each([["Send.", unsure], ["Yes.", doubt("unclear", "Yes")]] as const)("takes an unclear %s that is sure enough for the answer it waits for", async (words, doubts) => {
    await b.utters(words, [...doubts], undefined, { speechMs: 480, sureToAnswer: true });
    expect(sent()).toEqual(["Merge ticket 234."]);
  });

  it.each([
    ["any other yes", "Yeah.", doubt("unclear", "Yeah"), { level: -20, speechMs: 480 }],
    ["more than the button’s word", "Send it.", doubt("unclear", "Send it"), { level: -20, speechMs: 480 }],
    ["another question’s button", "Go.", doubt("unclear", "Go"), { level: -20, speechMs: 480 }],
    ["a click", "Send.", unsure, { level: -20, speechMs: 200 }],
    ["a voice from far away", "Send.", unsure, { level: -60, speechMs: 480 }],
    ["what nobody said", "Send.", [...doubt("made_up", "Send."), ...doubt("unclear", "Send")], { level: -20, speechMs: 480 }],
  ] as const)("asks more of %s", async (_, words, doubts, { level, speechMs }) => {
    await b.utters("Fix it.", [], -20);
    await heardAll();
    await b.utters(words, [...doubts], level, { speechMs, sureToAnswer: true });
    expect(sent()).not.toContain("Merge ticket 234.");
    expect(b.state.question).toBeDefined();
  });

  it("takes no unclear “send” that was begun while the question was read, or is its echo", async () => {
    await b.utters("Help.");
    await b.utters("Send.", unsure, undefined, { speechMs: 480, sureToAnswer: true });
    expect(sent()).toEqual([]);
    expect(b.state.question).toBeDefined();
  });

  it.each([["from far away", [], -60], ["that nobody said", doubt("made_up", "Send."), -20]] as const)("isn't answered by a “send” %s", async (_, doubts, level) => {
    await b.utters("Fix it.", [], -20);
    await heardAll();
    await b.utters("Send.", [...doubts], level, 480);
    expect(sent()).toEqual([]);
    expect(b.state.question).toBeDefined();
  });

  it("answers a person who speaks to it each time", async () => {
    for (let i = 1; i <= 6; i++) {
      await b.utters("Yes.", doubt("unclear", "Yes")); // oxlint-disable-line no-await-in-loop -- said in turn
      expect(b.announced).toHaveLength(1 + i);
      await heardAll(); // oxlint-disable-line no-await-in-loop -- as above
    }
    expect(last()).toContain("What would you like to do?");
  });

  it("doesn't go on for ever over a television, but still helps", async () => {
    const television = async () => { await b.utters("And now the weather."); await heardAllNew(); };
    for (let i = 0; i < 6; i++) await television(); // oxlint-disable-line no-await-in-loop -- said in turn
    expect(b.announced).toHaveLength(4);
    expect(last()).toMatch(/Say “help” to hear what I asked\. I’ll wait until you are ready\.$/);
    expect(b.state.notice).toContain("And now the weather");
    await b.utters("Help.");
    expect(last()).toContain("What would you like to do?");
    await heardAll();
    const { length } = b.announced;
    await television();
    expect(b.announced).toHaveLength(length + 1);
  });

  it("tells whoever speaks once it was quiet for a while", async () => {
    for (let i = 0; i < 4; i++) { await b.utters("And now the weather."); await heardAllNew(); } // oxlint-disable-line no-await-in-loop -- said in turn
    expect(b.announced).toHaveLength(4);
    await pass(b, 30_000);
    await b.utters("Do the thing.");
    expect(b.announced).toHaveLength(5);
  });

  let ended = 0;
  beforeEach(() => { ended = 1; });
  // Nothing is said once it has had enough.
  async function heardAllNew() {
    if (b.announced.length === ended) return;
    ended = b.announced.length;
    await heardOut(b);
  }

  it.each([["a voice far away", "And now the weather.", [], -60], ["a cough", "Hm.", doubt("brief", "Hm."), -20], ["what nobody said", "Thank you.", doubt("made_up", "Thank you."), -20]] as const)(
    "says nothing to %s", async (_, words, doubts, level) => {
      await b.utters("Fix it.", [], -20);
      await heardAll();
      const { length } = b.announced;
      await b.utters(words, [...doubts], level);
      expect(b.announced).toHaveLength(length);
      expect(b.state.question).toBeDefined();
    });
});

describe("by the button", () => {
  beforeEach(async () => {
    await b.enter();
    await b.say("Merge ticket 234.", doubt("critical", "234"));
    await heardOut(b);
  });

  it("helps too", async () => {
    await b.say("What are we stuck on?");
    expect(b.announced.slice(1).join(" ")).toMatch(/^I’m waiting to hear .*What would you like to do\?$/);
    expect(b.state.question).toBeDefined();
    expect(b.chat.sent).toEqual([]);
  });

  it("answers each time, whatever is said, as it can only be for the page", async () => {
    for (let i = 1; i <= 5; i++) {
      await b.say("And now the weather."); // oxlint-disable-line no-await-in-loop -- said in turn
      expect(b.announced).toHaveLength(1 + i);
    }
    expect(last()).toContain("What would you like to do?");
  });

  it.each([["Discard.", []], ["Dismiss.", []], ["Send.", ["Merge ticket 234."]]])("does what the button says at %s", async (words, sends) => {
    await b.say(words, doubt("brief", words));
    expect([b.state.question, sent()]).toEqual([undefined, sends]);
  });
});

it.each(["Help.", "What are we stuck on?", "Discard that.", "Send."])("is for the agent with no question open: %s", async words => {
  await b.enter();
  await b.handsFree();
  await b.utters(words);
  await pass(b, 1000);
  expect(b.chat.sent.map(({ text }) => text)).toEqual([words]);
});

describe("chats that are called what answers a question", () => {
  beforeEach(async () => {
    b.chat.add({ id: "20", title: "Help" });
    b.chat.add({ id: "21", title: "Discard" });
    await b.enter();
    await b.handsFree();
  });

  it("can be gone to by name", async () => {
    await b.utters("Switch to the help chat.");
    await b.utters("Switch to the discard chat.");
    expect(b.shown).toEqual(["20", "21"]);
  });

  it("are chosen from the list by their place, as their names answer the page", async () => {
    await b.utters("Switch chats.");
    await heardOut(b);
    await pass(b, 1000);
    await b.utters("Help.");
    expect(b.shown).toEqual(["list"]);
    expect(b.state.command).toBeDefined();
    await heardAll();
    const { ask } = b.state.command!;
    const at = "choices" in ask ? ask.choices.findIndex(({ id }) => id === "20") : -1;
    await b.utters(["The first one.", "The second one.", "The third one."][at]);
    expect(b.shown).toEqual(["list", "20"]);
  });
});
