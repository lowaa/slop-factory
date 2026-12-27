import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { reply, said, VoiceBench } from "../test/voice";
import { pass } from "../test/voice_clock";
import { isEcho } from "./echo";
import { settingsOf } from "./settings";
import { parseAnswer, parseCommand } from "./phrases";
import { spokenOrder } from "./spoken_order";
import { allFillers } from "./wording";

let b: VoiceBench;
beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
  await b.enter();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

const tones = () => b.speakers.flatMap(({ log }) => log).filter(line => line === "cue").length;
const isFiller = (text: string) => allFillers.includes(text);
const words = () => b.announced.filter(isFiller);
const stopped = () => b.stream.sent.flatMap(m => m.kind === "stop_playback" ? [m.playbackId] : []);
const lastSaid = () => b.stream.sent.findLast(m => m.kind === "speak")!;

const working = (messages = [said("10", "Fix it.")]) => b.chat.update({ working: true, turn: "10" }, messages);
const answers = () => b.chat.update({ working: false }, [reply("11", "10", "It is fixed.")]);
const reports = (id: string, text: string) => b.chat.update({ working: true, turn: "10" }, [reply(id, "10", text)]);

// The words are made, begin and end.
async function areHeard() {
  await b.stream.receive({ kind: "speech_prepared", playbackId: lastSaid().playbackId, speechClass: "announcement", fallback: "" });
  b.sounds();
  await b.finishes();
}

async function asks(text = "Fix it.") {
  await b.handsFree();
  await b.utters(text);
  working();
}

describe("a request that was said", () => {
  it.each([["hands-free", async () => { await b.handsFree(); await b.utters("Fix it."); }], ["with the button", () => b.say("Fix it.")]])("is answered with a sound at once, %s", async (_, says) => {
    await says();
    expect(b.chat.sent).toHaveLength(1);
    expect(tones()).toBe(1);
    expect(b.announced).toEqual([]);
  });

  it("gets a few words after about two seconds, and no sooner", async () => {
    await asks();
    await pass(b, 1600);
    expect(words()).toEqual([]);
    await pass(b, 200);
    expect(words()).toHaveLength(1);
    expect(tones()).toBe(1);
  });

  it("gets none if the answer is quicker", async () => {
    await asks();
    await pass(b, 1500);
    answers();
    await pass(b, 60_000);
    expect(words()).toEqual([]);
    expect(b.spoken).toEqual(["It is fixed."]);
  });

  it("gets other words the next time", async () => {
    await asks();
    await pass(b, 1800);
    await areHeard();
    answers();
    await b.playsOut();
    await b.utters("And the docs.");
    b.chat.update({ working: true, turn: "11" }, [said("11", "And the docs.")]);
    await pass(b, 1800);
    expect(new Set(words()).size).toBe(2);
  });

  it("is said to be in line while the agent does something else", async () => {
    b.chat.update({ working: true, turn: "5" });
    await b.handsFree();
    await b.utters("Fix it.");
    b.chat.update({ working: true, turn: "5", queued: ["10"] }, [said("10", "Fix it.")]);
    await pass(b, 1800);
    expect(words()).toEqual(["That’s next in line."]);
  });

  it("isn't said to be worked on before the page knows that it is", async () => {
    await b.handsFree();
    await b.utters("Fix it.");
    await pass(b, 10_000);
    expect(words()).toEqual([]);
  });

  it("gets more words after about 15 s, and then seldom", async () => {
    await asks();
    await pass(b, 1800);
    await areHeard();
    await pass(b, 12_800);
    expect(words()).toHaveLength(1);
    await pass(b, 400);
    expect(words()).toHaveLength(2);
    expect(words()[1]).toMatch(/still/i);
    await areHeard();
    await pass(b, 55_000);
    expect(words()).toHaveLength(2);
    await pass(b, 6000);
    expect(words()).toHaveLength(3);
    await areHeard();
    await pass(b, 290_000);
    expect(words()).toHaveLength(3);
  });

  it("leaves room for what the agent says itself", async () => {
    await asks();
    await pass(b, 1000);
    reports("11", "I am reading the logs.");
    reports("12", "I found the cause."); // which shows that the one before wasn't the reply
    await pass(b, 2000);
    expect(lastSaid()).toMatchObject({ source: "progress" });
    expect(words()).toEqual([]);
    await b.stream.receive({ kind: "speech_prepared", playbackId: lastSaid().playbackId, speechClass: "milestone", fallback: "" });
    await b.finishes();
    await pass(b, 1500); // the next one is asked for, and comes too soon to be said
    await b.finishes();
    await pass(b, 11_000);
    expect(words()).toEqual([]);
    await pass(b, 1000);
    expect(words()).toHaveLength(1);
    expect(words()[0]).toMatch(/still/i);
  });

  it("gets what the agent said it is doing, once that is due", async () => {
    await asks();
    reports("11", "I am reading the logs.");
    reports("12", "I found the cause.");
    await b.stream.receive({ kind: "speech_prepared", playbackId: lastSaid().playbackId, speechClass: "milestone", fallback: "" });
    await b.finishes();
    await pass(b, 4000);
    await b.finishes(); // too soon to be said
    await pass(b, 10_000);
    await areHeard();
    await pass(b, 61_000);
    expect(lastSaid()).toMatchObject({ source: "progress", text: "I found the cause.", noMilestone: false });
  });
});

async function nothing() {
  await pass(b, 20_000);
  expect(tones()).toBe(0);
  expect(words()).toEqual([]);
}

it("doesn't say what the agent did for a request that was cancelled", async () => {
  await asks();
  reports("11", "I am reading the logs.");
  reports("12", "I found the cause.");
  await b.stream.receive({ kind: "speech_prepared", playbackId: lastSaid().playbackId, speechClass: "milestone", fallback: "" });
  await b.finishes();
  await pass(b, 4000);
  await b.finishes(); // too soon to be said
  await b.desk.cancelTurn({ chat: { id: "7", title: "Review component" }, turn: "10" });
  b.chat.update({ working: false });
  await pass(b, 60_000);
  await b.utters("Update the docs.");
  b.chat.update({ working: true, turn: "11" }, [said("11", "Update the docs.")]);
  await pass(b, 1800);
  await areHeard();
  await pass(b, 13_200);
  expect(words()).toHaveLength(2);
  expect(lastSaid()).toMatchObject({ source: "announcement" });
});

describe("no sound and no words", () => {
  it("for what is typed", async () => {
    await b.handsFree();
    b.desk.type("Fix it.");
    b.desk.sendTyped();
    await b.settle();
    working();
    expect(b.chat.sent).toHaveLength(1);
    await nothing();
  });

  it.each(["Stop.", "Switch to the planning chat.", "Cancel the turn."])("for what the page does itself: %s", async text => {
    b.chat.add({ id: "8", title: "Slop Voice planning" });
    b.chat.update({ working: true, turn: "10" });
    await b.handsFree();
    await b.utters(text);
    expect(b.chat.sent).toEqual([]);
    await nothing();
  });

  it("if they are turned off", async () => {
    b.desk.personalise({ signals: false });
    await asks();
    expect(b.chat.sent).toHaveLength(1);
    await nothing();
  });

  it("in quiet hours", async () => {
    b.desk.personalise({ quietHours: "11:00-13:00" });
    await asks();
    expect(b.chat.sent).toHaveLength(1);
    await nothing();
  });
});

describe("words that fill a silence", () => {
  beforeEach(async () => {
    await asks();
    await pass(b, 1800);
    expect(words()).toHaveLength(1);
  });

  it.each([["the button", () => { b.desk.stopSpeaking(); return b.settle(); }], ["a word", () => b.utters("Stop.")]])("stop for good with %s, and the reply is read all the same", async (_, stop) => {
    const { playbackId } = lastSaid();
    b.sounds();
    await stop();
    expect(stopped()).toContain(playbackId);
    expect(b.chat.cancelled).toEqual([]);
    await b.finishes(playbackId);
    await pass(b, 120_000);
    expect(words()).toHaveLength(1);
    answers();
    expect(b.spoken).toEqual(["It is fixed."]);
  });

  it("aren't said if the reply comes before they are made", () => {
    const { playbackId } = lastSaid();
    answers();
    expect(stopped()).toEqual([playbackId]);
    expect(b.spoken).toEqual(["It is fixed."]);
  });

  it("finish before a reply that comes while they are heard", async () => {
    await b.stream.receive({ kind: "speech_prepared", playbackId: lastSaid().playbackId, speechClass: "announcement", fallback: "" });
    b.sounds();
    answers();
    expect(stopped()).toEqual([]);
    expect(b.spoken).toEqual(["It is fixed."]);
  });

  it("aren't sent to the agent when the microphone hears them", async () => {
    const text = words()[0];
    b.sounds();
    await b.utters(text);
    expect(b.chat.sent).toHaveLength(1);
  });

  it("give way when the user goes on, whose words still belong to the same request", async () => {
    const { playbackId } = lastSaid();
    b.sounds();
    b.chat.snapshots["7"].messages.push(said("10", "Fix it."));
    await b.starts();
    expect(stopped()).toContain(playbackId);
    await b.ends();
    await b.written("But change nothing yet.");
    expect(b.chat.sent.at(-1)).toMatchObject({ action: "join", turn: "10", text: "But change nothing yet." });
    expect(tones()).toBe(2);
  });

  it("aren't said of a turn that is over, though the agent goes on with another", async () => {
    await areHeard();
    b.chat.update({ working: true, turn: "12" }, [reply("11", "10", "It is fixed."), said("12", "Typed elsewhere.")]);
    await b.playsOut();
    await pass(b, 120_000);
    expect(words()).toHaveLength(1);
  });

  it("aren't said of somebody else's turn, after one that ended with nothing said", async () => {
    await areHeard();
    b.chat.update({ working: true, turn: "12" }, [said("12", "Typed elsewhere.")]);
    await pass(b, 120_000);
    expect(words()).toHaveLength(1);
  });

  it("are said of a request that the user added to", async () => {
    b.chat.snapshots["7"].messages.push(said("10", "Fix it."));
    await b.utters("But change nothing yet.");
    working([said("11", "But change nothing yet.")]);
    await pass(b, 1800);
    expect(b.chat.sent.at(-1)).toMatchObject({ action: "join" });
    expect(words()).toHaveLength(2);
  });

  it("end with a turn that is cancelled", async () => {
    await areHeard();
    await b.desk.cancelTurn({ chat: { id: "7", title: "Review component" }, turn: "10" });
    await pass(b, 60_000);
    expect(words()).toHaveLength(1);
  });

  it("don't follow the user to another chat", async () => {
    b.chat.add({ id: "8", title: "Other" });
    await areHeard();
    b.page.go("8");
    await b.settle();
    b.chat.give({ kind: "status", status: "live" });
    await pass(b, 60_000);
    expect(words()).toHaveLength(1);
  });

  // A cough, or the words' own echo, isn't a wish for silence.
  it("go on after a sound that was no words", async () => {
    b.sounds();
    await b.starts();
    expect(stopped()).toHaveLength(1);
    await b.finishes();
    await b.ends();
    await b.written("");
    await pass(b, 13_000);
    expect(words()).toHaveLength(2);
  });

  it("wait while the user talks", async () => {
    await areHeard();
    await pass(b, 12_000);
    await b.starts();
    await pass(b, 20_000);
    expect(words()).toHaveLength(1);
    await b.ends();
    await b.written("");
    await pass(b, 13_000);
    expect(words()).toHaveLength(2);
  });
});

it.each(allFillers)("says nothing that could be meant for the page, or be a user's own “stop”: %s", text => {
  expect(parseCommand(text)).toBeUndefined();
  expect(parseAnswer(text)).toBeUndefined();
  expect(spokenOrder(text)).toBeUndefined();
  for (const order of ["Stop.", "Cancel.", "Yes.", "No."]) expect(isEcho(order, { text, filler: true })).toBe(false);
});

it("is on unless it was turned off", () => {
  expect(settingsOf({}, { options: {} }).signals).toBe(true);
  expect(settingsOf({ signals: false }, { options: {} }).signals).toBe(false);
});
