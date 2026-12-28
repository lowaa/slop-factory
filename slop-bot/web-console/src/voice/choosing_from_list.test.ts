import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceBench } from "../test/voice";
import { heardOut, LAG_MS } from "../test/voice_clock";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
const add = (id: string, title: string) => { b.chat.add({ id, title }); };
const only = (...ids: string[]) => { b.chat.recent = b.chat.recent.filter(({ id }) => ids.includes(id)); };

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  for (const [id, title] of [["8", "Garden plans"], ["9", "Tax return"], ["10", "Sourdough"], ["11", "Holiday in Norway"], ["12", "Garden shed"]]) add(id, title);
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

const which = "Which chat? First, Garden plans. Second, Tax return. Third, Sourdough.";
const brief: Doubt[] = [{ words: "", reason: "brief" }];
// A number is in doubt wherever it is said.
const numbered: Doubt[] = [{ words: "2", reason: "critical" }];

async function asked(words = "Switch chats.") {
  await b.utters(words);
  await heardOut(b);
}

// Nothing is asked any more, the chat is shown again, and it is the same one.
function stays() {
  expect(b.state.command).toBeUndefined();
  expect(b.shown).toEqual(["list", "chat"]);
  expect(b.state.chat?.id).toBe("7");
  expect(b.chat.sent).toEqual([]);
  expect(b.isHeard()).toBe(true);
  expect(b.microphonesOpened).toBe(1); // and was never off
}

describe("asking for the chats hands-free", () => {
  it.each([
    "Switch chats.", "Switch chat.", "Change chat.", "Show my chats.", "Switch to another chat.", "Switch to a different chat.", "Go to some other chat.", "Take me to one of my other chats.",
  ])("opens the list and asks which, then listens: %s", async words => {
    await b.utters(words);
    expect(b.shown).toEqual(["list"]);
    expect(b.announced).toEqual([which]);
    expect(b.state.command?.aloud).toBe(true);
    await heardOut(b);
    expect(b.isHeard()).toBe(true);
    expect(b.microphonesOpened).toBe(1);
  });

  it("offers the only other one", async () => {
    only("7", "8");
    await asked();
    expect(b.announced).toEqual(["Switch to Garden plans?"]);
    await b.utters("Yes.");
    expect(b.shown).toEqual(["list", "8"]);
  });

  it("says that there is no other, and goes on listening", async () => {
    only("7");
    await b.utters("Switch chats.");
    expect(b.announced).toEqual(["There is no other conversation to go to."]);
    await heardOut(b);
    expect(b.shown).toEqual([]);
    expect(b.isHeard()).toBe(true);
  });

  it("says that the chats can't be had, and goes on listening", async () => {
    b.chat.list = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
    await b.utters("Switch chats.");
    expect(b.announced).toEqual(["Slop-bot didn’t answer. Check the connection, then try again."]);
    await heardOut(b);
    expect(b.shown).toEqual([]);
    expect(b.isHeard()).toBe(true);
  });

  it("reads out only names that can be said, and counts by those", async () => {
    b.chat.recent = b.chat.recent.slice(0, 1);
    for (const [id, title] of [
      ["20", "Voice chat, 27 December at 12:05 pm"], ["21", "fix/voice_page"], ["22", "A name that goes on for much longer than anybody would ever say"],
      ["23", "Bus stops"], ["24", "2026"], ["25", "Mars"], ["26", "Venus"],
    ]) add(id, title);
    await asked();
    expect(b.announced).toEqual(["Which chat? First, Mars. Second, Venus."]);
    expect(b.state.command?.ask).toMatchObject({ more: true });
    await b.utters("The second one.");
    expect(b.shown).toEqual(["list", "26"]);
  });

  it("only asks if none can be said, and still takes a place", async () => {
    b.chat.recent = b.chat.recent.slice(0, 1);
    add("20", "fix/voice_page");
    add("21", "fix/voice_desk");
    await asked();
    expect(b.announced).toEqual(["Which chat?"]);
    await b.utters("The first one.");
    expect(b.shown).toEqual(["list", "20"]);
  });
});

describe("answering over the list", () => {
  it.each([
    ["Tax return.", "9"], ["Sourdough", "10"], ["Sour dough.", "10"], ["Garden plans", "8"], ["The tax return chat.", "9"], ["Switch to tax return.", "9"], ["Switch to the tax return chat, please.", "9"],
    ["I want sourdough, please.", "10"], ["The first one.", "8"], ["The second one.", "9"], ["Second.", "9"], ["The last one.", "10"],
    // Not one that was read out.
    ["Holiday in Norway.", "11"], ["Norway.", "11"], ["Garden shed.", "12"],
  ])("goes to the one that is meant: %s", async (words, id) => {
    await asked();
    await b.utters(words);
    expect(b.shown).toEqual(["list", id]);
    expect(b.state).toMatchObject({ chat: { id }, command: undefined });
    expect(b.announced.at(-1)).toMatch(/^Now in /);
    expect(b.chat.sent).toEqual([]);
    await heardOut(b);
    expect(b.isHeard()).toBe(true);
  });

  it("takes a short name for an answer", async () => {
    add("13", "Tea");
    await asked();
    await b.utters("Tea.", brief);
    expect(b.shown).toEqual(["list", "13"]);
  });

  it.each([
    ["First.", "8"], ["Second.", "9"], ["Third.", "10"], ["Last.", "10"], ["One.", "8"], ["Two.", "9"], ["Three.", "10"],
    ["Number two.", "9"], ["The second one.", "9"],
    // What an engine writes for them.
    ["1", "8"], ["2", "9"], ["2.", "9"], ["3.", "10"], ["Number 2.", "9"], ["1st.", "8"], ["2nd.", "9"], ["3rd.", "10"],
  ])("takes a place for an answer, however short it was: %s", async (words, id) => {
    for (const doubts of [[], brief, numbered]) {
      await asked(); // oxlint-disable-line no-await-in-loop -- one after the other
      await b.utters(words, doubts); // oxlint-disable-line no-await-in-loop -- said in turn
      expect(b.shown.splice(0)).toEqual(["list", id]);
      b.page.go("7");
      await b.settle(); // oxlint-disable-line no-await-in-loop -- as above
      b.shown.splice(0);
      await heardOut(b); // oxlint-disable-line no-await-in-loop -- as above
    }
    expect(b.chat.sent).toEqual([]);
  });

  it.each(["Third.", "Three.", "3."])("asks again about a place that isn't on offer, however short it was: %s", async words => {
    only("7", "8", "9");
    await asked();
    await b.utters(words, brief);
    expect(b.state.command).toBeDefined();
    expect(b.shown).toEqual(["list"]);
    expect(b.announced.at(-1)).toContain("Which chat?");
    expect(b.announced).toHaveLength(2);
  });

  it.each([["Second.", "Second"], ["Two.", "Two"], ["2.", "Two"], ["Two.", "To"]])("means a chat's own name before a place: %s", async (words, title) => {
    add("13", title);
    await asked();
    await b.utters(words, brief);
    expect(b.shown).toEqual(["list", "13"]);
  });

  it("means the number in a name before a place", async () => {
    only("7");
    add("13", "Phase 2");
    add("14", "Phase 3");
    await asked();
    await b.utters("Two.", brief);
    expect(b.shown).toEqual(["list", "13"]);
  });

  it("means the place, if a word of it is only a part of a name", async () => {
    add("13", "First draft");
    await asked();
    await b.utters("First.");
    expect(b.shown).toEqual(["list", "8"]);
  });

  it("goes to one at a tap", async () => {
    await asked();
    b.desk.pickChat(b.state.command!.key, "9");
    await b.settle();
    expect(b.shown).toEqual(["list", "9"]);
    expect(b.state.command).toBeUndefined();
  });

  it("means the one that was read out, of two that go by the name", async () => {
    await asked();
    await b.utters("Garden.");
    expect(b.shown).toEqual(["list", "8"]);
  });

  it("asks which of two that weren't, and takes a place", async () => {
    add("13", "Bike repair");
    add("14", "Bike trip");
    await asked();
    await b.utters("Bike.");
    expect(b.announced.at(-1)).toBe("Which one? First, Bike repair. Second, Bike trip.");
    await heardOut(b);
    await b.utters("The second one.");
    expect(b.shown).toEqual(["list", "14"]);
  });

  it("asks which of two that sound the same", async () => {
    add("13", "Tea");
    add("14", "Tee");
    await asked();
    await b.utters("Tea.");
    expect(b.shown).toEqual(["list"]);
    expect(b.announced.at(-1)).toBe("Which one? First, Tea. Second, Tee.");
  });

  it("asks which of two that sound the same, though both were read out", async () => {
    b.chat.recent = b.chat.recent.slice(0, 2);
    add("13", "Tea");
    add("14", "Tee");
    await asked();
    await b.utters("Tea.");
    expect(b.announced.at(-1)).toBe("Which one? First, Tea. Second, Tee.");
    await heardOut(b);
    await b.utters("Tea.");
    expect(b.announced.at(-1)).toContain("I heard “Tea”.");
    await heardOut(b);
    await b.utters("The first one.");
    expect(b.shown).toEqual(["list", "13"]);
  });

  it("offers one that comes close, and goes there on a yes", async () => {
    await asked();
    await b.utters("Holiday Norwey.");
    expect(b.announced.at(-1)).toBe("No conversation is called holiday norwey. Did you mean Holiday in Norway?");
    await heardOut(b);
    await b.utters("Yes.");
    expect(b.shown).toEqual(["list", "11"]);
  });

  it("asks again about what isn't clear, saying what it heard, and stays open", async () => {
    await asked();
    await b.utters("Run the tests.");
    const again = "I heard “Run the tests”. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?";
    expect(b.announced).toEqual([which, again]);
    expect(b.state.notice).toContain("That sounded like “Run the tests.”.");
    await heardOut(b);
    await b.utters("Check the logs.");
    expect(b.announced.at(-1)).toMatch(/^I heard “Check the logs”\./);
    expect(b.state.notice).toContain("That sounded like “Check the logs.”.");
    expect(b.chat.sent).toEqual([]);
    await heardOut(b);
    await b.utters("Tax return.");
    expect(b.shown).toEqual(["list", "9"]);
  });

  it("doesn't say back what would keep “cancel” from being heard", async () => {
    await asked();
    await b.utters("Stop the build now.");
    expect(b.announced.at(-1)).toBe("I didn’t catch that. Which chat? Say its name, “the first one” or “leave it”. What would you like to do?");
    b.sounds();
    expect(b.isHeard()).toBe(true);
  });

  it("goes nowhere by a name that may have been misheard", async () => {
    await asked();
    await b.utters("Tax return.", [{ words: "Tax", reason: "unclear" }]);
    expect(b.shown).toEqual(["list"]);
    expect(b.announced.at(-1)).toContain("I heard “Tax return”.");
  });
});

describe("leaving the list", () => {
  it.each(["Cancel.", "No.", "Never mind.", "Stop."])("stays in this chat, once it was read: %s", async words => {
    await asked();
    await b.utters(words);
    stays();
  });

  it.each(["Cancel.", "Stop."])("stays in this chat, while it still talks: %s", async words => {
    await b.utters("Switch chats.");
    const playback = b.sounds();
    expect(b.isHeard()).toBe(true);
    await b.starts(playback);
    await vi.advanceTimersByTimeAsync(LAG_MS);
    await b.ends();
    await b.written(words);
    expect(b.announced).toEqual([which]);
    expect(b.state.speaking).toBe(false);
    stays();
  });

  it("stays in this chat at a “cancel” after it asked which of two, or once more", async () => {
    add("13", "Bike repair");
    add("14", "Bike trip");
    await asked();
    await b.utters("Run the tests.");
    await heardOut(b);
    await b.utters("Bike.");
    await heardOut(b);
    await b.utters("Cancel.");
    stays();
  });

  it("stays in this chat at a tap", async () => {
    await asked();
    b.desk.dropCommand(b.state.command!.key);
    await b.settle();
    stays();
  });

  it("asks nothing more once the list was left by touch, or hands-free ended", async () => {
    await asked();
    b.desk.setAway(false);
    expect(b.state.command).toBeUndefined();
    expect(b.isHeard()).toBe(true);
    await asked();
    b.desk.setAway(true); // for a new chat, say
    expect(b.state.command).toBeUndefined();
    expect(b.microphones).toBe(0);
    b.desk.setAway(false);
    await b.settle();
    await asked();
    b.desk.endHandsFree();
    expect(b.state.command).toBeUndefined();
    expect(b.shown).toEqual(["list", "list", "list"]);
  });

  it("isn't heard while muted, and is again after that", async () => {
    await asked();
    b.desk.mute(true);
    expect(b.microphones).toBe(0);
    b.desk.mute(false);
    await b.settle();
    await b.utters("Tax return.");
    expect(b.shown).toEqual(["list", "9"]);
  });
});

describe("opening the list otherwise", () => {
  it("says and asks nothing by touch, and doesn't listen", async () => {
    b.desk.setAway(true, true);
    await b.settle();
    expect(b.announced).toEqual([]);
    expect(b.state.command).toBeUndefined();
    expect(b.microphones).toBe(0);
  });

  it("says and asks nothing by the button", async () => {
    b.desk.endHandsFree();
    await b.connect();
    await b.say("Switch chats.");
    expect(b.shown).toEqual(["list"]);
    expect(b.announced).toEqual([]);
    expect(b.state.command).toBeUndefined();
  });

  it("opens by the button also with nothing else in it, or out of reach", async () => {
    b.desk.endHandsFree();
    await b.connect();
    only("7");
    await b.say("Switch chats.");
    b.chat.list = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
    await b.say("Show my chats.");
    expect(b.shown).toEqual(["list", "list"]);
    expect(b.announced).toEqual([]);
  });

  it("asks nothing if hands-free ended while the chats were looked for", async () => {
    const list = b.chat.list.bind(b.chat);
    let come!: () => void;
    const coming = new Promise<void>(resolve => { come = resolve; });
    b.chat.list = query => coming.then(() => list(query));
    await b.utters("Show my chats.");
    b.desk.endHandsFree();
    await b.connect();
    come();
    await b.settle();
    expect(b.shown).toEqual(["list"]);
    expect(b.state.command).toBeUndefined();
  });
});
