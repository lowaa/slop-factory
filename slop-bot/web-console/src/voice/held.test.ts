import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";

const brief = (words: string): Doubt[] => [{ words, reason: "brief" }];
const madeUp = (words: string): Doubt[] => [{ words, reason: "made_up" }];

let b: VoiceBench;
const texts = () => b.chat.sent.map(({ text }) => text);
const held = () => b.state.held.map(({ text, why }) => `${why}: ${text}`);
const unsent = () => b.state.unsent.map(({ text, why }) => `${why}: ${text}`);

describe("what hands-free hears and nobody may have said", () => {
  beforeEach(async () => {
    b = new VoiceBench();
    await b.enter();
    await b.handsFree();
  });

  afterEach(() => { vi.useRealTimers(); });

  it.each([["Then.", brief], ["Thank you.", madeUp]])("isn't sent by itself: %s", async (words, doubts) => {
    await b.utters(words, doubts(words));
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question).toBeUndefined();
    expect(held()).toEqual([`${doubts(words)[0].reason}: ${words}`]);
    expect(b.microphones).toBe(1);

    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(texts()).toEqual([words]);
    expect(b.state.held).toEqual([]);
  });

  it("can be dismissed, and sent after all, once", async () => {
    await b.utters("Thank you.", madeUp("Thank you."));
    const [{ key }] = b.state.held;
    b.desk.dropHeldWords(key);
    expect(b.state.held).toEqual([]);
    expect(b.chat.sent).toEqual([]);
    b.desk.sendHeld(key);
    b.desk.sendHeld(key);
    await b.settle();
    expect(texts()).toEqual(["Thank you."]);
    expect(b.state.unsent).toEqual([]);
  });

  it("holds up nothing that is said after it, and keeps the last eight", async () => {
    for (const words of ["One.", "Two.", "Three.", "Four.", "Five.", "Six.", "Seven.", "Eight.", "Nine."]) await b.utters(words, brief(words)); // oxlint-disable-line no-await-in-loop -- said in turn
    await b.utters("Run the tests.");
    expect(texts()).toEqual(["Run the tests."]);
    expect(held()).toEqual(["Two.", "Three.", "Four.", "Five.", "Six.", "Seven.", "Eight.", "Nine."].map(words => `brief: ${words}`));
  });

  it("stays with its conversation", async () => {
    b.chat.add({ id: "8", title: "Other" });
    await b.utters("One.", brief("One."));
    b.desk.select("8");
    await b.settle();
    expect(b.state.held).toEqual([]);
    await b.handsFree();
    await b.utters("Then.", brief("Then."));
    expect(held()).toEqual(["brief: Then."]);
  });

  it("still takes a brief stop for the page's own", async () => {
    b.chat.update({ working: true, turn: "12" });
    await b.utters("Stop.", brief("Stop."));
    expect(b.state.held).toEqual([]);
    expect(b.state.notice).toContain("still working");
    expect(b.chat.sent).toEqual([]);
  });

  it.each([["Start talking.", []], ["Start.", []], ["Start.", brief("Start.")]])("holds back a stop heard as %j %j, and sends it if it was meant", async (words, doubts) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    await b.utters(words, doubts);
    await vi.advanceTimersByTimeAsync(1000);
    expect(b.chat.sent).toEqual([]);
    expect(held()).toEqual([`stop: ${words}`]);
    vi.useRealTimers();

    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(texts()).toEqual([words]);
  });

  it.each(["Start talking.", "Start."])("silences what is still to be read, for a stop heard as %j", async words => {
    await b.utters("Fix the bug.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix the bug.")]);
    await b.starts();
    b.chat.update({ ...idle }, [reply("13", "10", "Done.")]);
    await b.ends();
    await b.written(words);
    expect(texts()).toEqual(["Fix the bug."]);
    expect(b.spoken).toEqual([]);
    expect(b.state.unspoken).toEqual(["13"]);
  });

  it.each(["Start the build.", "Start it."])("sends %j", async words => {
    await b.utters(words);
    expect(texts()).toEqual([words]);
  });

  it("sends a request that a pause cut after its start", async () => {
    await cut("Start.", "The build.");
    expect(texts()).toEqual(["Start. The build."]);
    expect(held()).toEqual([]);
  });

  it("sends a request that goes on once its start is written down", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    await b.utters("Start.", brief("Start."));
    expect(held()).toEqual([]);
    await b.utters("The build.");
    await vi.advanceTimersByTimeAsync(1000);
    expect(texts()).toEqual(["Start. The build."]);
    expect(held()).toEqual([]);
  });

  it("keeps a stop that was misheard before an order about what was held already", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    await b.utters("Bye.", madeUp("Bye."));
    await cut("Start.", "Dismiss that.");
    await vi.advanceTimersByTimeAsync(1000);
    expect(held()).toEqual(["stop: Start."]);
    expect(unsent()).toEqual(["made_up: Bye."]);
    expect(b.chat.sent).toEqual([]);
  });

  it("doesn't add a misheard stop to what the user said", async () => {
    await cut("Fix the bug.", "Start talking.");
    expect(texts()).toEqual(["Fix the bug."]);
    expect(held()).toEqual(["stop: Start talking."]);
  });

  it("carries out a command once it is sent", async () => {
    b.chat.add({ id: "8", title: "Slop voice" });
    await b.utters("Open the slop voice chat", brief("Open the slop voice chat"));
    expect(b.shown).toEqual([]);
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.shown).toEqual(["8"]);
    expect(b.chat.sent).toEqual([]);
  });

  // What a pause cut: the rest begins before the first of it is written down.
  async function cut(first: string, rest: string, doubts: Doubt[] = [], levelDb?: number) {
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written(first, first === "Fix." ? brief(first) : [], -26);
    expect(b.chat.sent).toEqual([]);
    await b.ends();
    await b.written(rest, doubts, levelDb);
  }

  it("is sent as a part of something longer, if it is only brief", async () => {
    await cut("Fix the bug.", "Please.", brief("Please."));
    expect(texts()).toEqual(["Fix the bug. Please."]);
    expect(held()).toEqual([]);
  });

  it("is held as one if all of it is brief", async () => {
    await cut("Fix.", "Please.", brief("Please."));
    expect(b.chat.sent).toEqual([]);
    expect(held()).toEqual(["brief: Fix. Please."]);
  });

  it.each([
    ["made_up", "Thank you.", madeUp("Thank you."), undefined], ["distant", "And now the weather.", [], -45],
  ] as const)("isn't added to what the user said, if %s", async (why, words, doubts, levelDb) => {
    await cut("Fix the bug.", words, [...doubts], levelDb);
    expect(texts()).toEqual(["Fix the bug."]);
    expect(held()).toEqual([`${why}: ${words}`]);
  });

  it("says nothing of how loud the user is", async () => {
    await b.utters("Thank you.", madeUp("Thank you."), -10);
    await b.utters("Run the tests.", [], -26);
    expect(texts()).toEqual(["Run the tests."]);
  });

  it("holds up no reply, and joins the request if it is sent before one", async () => {
    await b.utters("Fix the bug.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix the bug.")]);
    await b.utters("Please.", brief("Please."));
    await b.utters("Thank you.", madeUp("Thank you."));
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.chat.sent.slice(1)).toMatchObject([{ action: "join", text: "Please.", turn: "10" }, { action: "join", text: "Thank you.", turn: "10" }]);
    await b.utters("Thanks.", madeUp("Thanks."));
    b.chat.update({ ...idle }, [reply("13", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
    expect(held()).toEqual(["made_up: Thanks."]);
  });

  it("is a new request if it is sent once the user heard how the work is going", async () => {
    await b.utters("Fix the bug.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix the bug.")]);
    await b.utters("Please.", brief("Please."));
    b.desk.personalise({ progress: "all" });
    b.chat.update({ working: true, turn: "10" }, [reply("11", "10", "Looking."), reply("12", "10", "Found it.")]);
    b.sounds();
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.chat.sent.at(-1)).toMatchObject({ action: "queue", text: "Please.", turn: "10" });
  });

  describe("a scrap that is most likely nobody's", () => {
    beforeEach(async () => { await b.utters("Run the tests.", [], -15, 900); });

    it.each([
      ["brief", "Then.", brief("Then."), -24], ["made_up", "Thank you.", madeUp("Thank you."), -24], ["distant", "The.", [], -40],
    ] as const)("goes straight to the unsent, if %s, and can be sent", async (why, words, doubts, level) => {
      await b.utters(words, [...doubts], level, 192);
      expect(held()).toEqual([]);
      expect(unsent()).toEqual([`${why}: ${words}`]);
      expect(texts()).toEqual(["Run the tests."]);
      b.desk.sendHeld(b.state.unsent[0].key);
      await b.settle();
      expect(texts()).toEqual(["Run the tests.", words]);
      expect(unsent()).toEqual([]);
    });

    it.each([
      ["as loud as the user", "Mars.", brief("Mars."), [-16, 160]], ["longer", "Thank you.", madeUp("Thank you."), [-24, 480]],
      ["of a length that isn't known", "Then.", brief("Then."), [-24, undefined]],
      ["a no", "No.", brief("No."), [-24, 192]], ["an order from far away", "Be quiet.", [], [-40, 192]], ["what stop is heard as", "Start.", [], [-40, 192]],
    ] as const)("is shown all the same if it is %s", async (_, words, doubts, sound) => {
      await b.utters(words, [...doubts], ...sound);
      expect(b.state.held.map(({ text }) => text)).toEqual([words]);
      expect(unsent()).toEqual([]);
    });

    it("leaves what is shown the newest, for an order about it", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await b.utters("Mars.", brief("Mars."), -16, 160);
      await b.utters("Then.", brief("Then."), -24, 160);
      expect(held()).toEqual(["brief: Mars."]);
      await b.utters("Dismiss that.", [], -15, 700);
      await vi.advanceTimersByTimeAsync(1000);
      expect(held()).toEqual([]);
      expect(unsent()).toEqual(["brief: Then.", "brief: Mars."]);
    });

    it("is shown if it is an order about what is held, which it didn't carry out", async () => {
      await b.utters("Dismiss that.", [], -40, 192);
      expect(unsent()).toEqual(["distant: Dismiss that."]);
      await b.utters("Mars.", brief("Mars."), -16, 160);
      await b.utters("Dismiss that.", [], -40, 192);
      expect(held()).toEqual(["brief: Mars.", "distant: Dismiss that."]);
    });

    it("is still a part of what the user said, and shown with a part that is none", async () => {
      await b.starts();
      await b.ends();
      await b.goesOn();
      await b.written("Fix.", brief("Fix."), -16, 200);
      await b.ends();
      await b.written("The.", brief("The."), -24, 160);
      expect(held()).toEqual(["brief: Fix. The."]);
      expect(unsent()).toEqual([]);
    });
  });

  describe("from someone further away", () => {
    beforeEach(async () => {
      await b.utters("Run the tests.", [], -26);
      b.chat.update({}, [reply("11", "10", "Done.")]);
      expect(texts()).toEqual(["Run the tests."]);
    });

    it("is told by its loudness, even if it is a command", async () => {
      b.chat.update({ ...idle, working: true, turn: "12" });
      await b.utters("And now the weather.", [], -45);
      await b.utters("Cancel the turn.", [], -45);
      expect(texts()).toHaveLength(1);
      expect(b.chat.cancelled).toEqual([]);
      expect(held()).toEqual(["distant: And now the weather.", "distant: Cancel the turn."]);
      await b.utters("Fix it.", [], -30);
      expect(texts().at(-1)).toBe("Fix it.");
    });

    it("can still be told to cancel the turn, at a tap", async () => {
      b.chat.update({ ...idle, working: true, turn: "12" });
      await b.utters("Cancel the turn.", [], -45);
      b.desk.sendHeld(b.state.held[0].key);
      await b.settle();
      expect(b.chat.cancelled).toHaveLength(1);
      expect(texts()).toHaveLength(1);
    });

    it("is told sooner where it is noisy", async () => {
      await b.utters("Fix it.", [], -35);
      expect(held()).toEqual([]);
      b.desk.personalise({ sensitivity: "low" });
      await b.utters("And now the weather.", [], -35);
      expect(held()).toEqual(["distant: And now the weather."]);
    });

    it("is the user after all if they send it", async () => {
      await b.utters("Fix it.", [], -45);
      b.desk.sendHeld(b.state.held[0].key);
      await b.settle();
      await b.utters("Then push it.", [], -45);
      expect(texts().slice(1)).toEqual(["Fix it.", "Then push it."]);
    });
  });
});

it("asks about a made-up phrase when the button was held", async () => {
  b = new VoiceBench();
  await b.enter();
  await b.say("Thank you.", madeUp("Thank you."));
  expect(b.chat.sent).toEqual([]);
  expect(b.state.held).toEqual([]);
  expect(b.state.question).toMatchObject({ why: "doubts", text: "Thank you." });
});
