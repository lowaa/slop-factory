import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Doubt } from "@slop-factory/voice";
import { VoiceBench } from "../test/voice";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  b = new VoiceBench();
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  b.chat.add({ id: "9", title: "Slop Factory review", scope: { kind: "repository", target: "slop-factory" } });
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

const merge: Doubt[] = [{ words: "234", reason: "critical" }];
// The test speaker's output lags this far behind what it was given.
const LAG_MS = 40;

function lastQuestion() {
  return b.stream.sent.flatMap(m => m.kind === "speak" && m.source === "announcement" ? [m.playbackId] : []).at(-1)!;
}

// The question being read reaches its end, as far as the page is told.
async function readToTheEnd(reason: "finished" | "failed" = "finished") {
  await b.stream.receive({ kind: "playback_ended", playbackId: lastQuestion(), reason, failure: reason === "failed" ? "failed" : "" });
  await b.settle();
}

// The question is heard, all of it, the device's lag included.
async function heard() {
  b.sounds();
  await readToTheEnd();
  await vi.advanceTimersByTimeAsync(LAG_MS);
}

describe("a question read out hands-free", () => {
  it("is answered aloud once it has been heard to its end", async () => {
    await b.utters("Merge ticket 234.", merge);
    expect(b.announced).toEqual(["You said: Merge ticket 234. There is no ticket 234. Is that right?"]);
    b.sounds();
    expect(b.isHeard()).toBe(false);
    expect(b.microphones).toBe(1);
    await readToTheEnd();
    expect(b.isHeard()).toBe(false);
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.isHeard()).toBe(true);
    await b.utters("Yes.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Merge ticket 234."]);
    expect(b.state.question).toBeUndefined();
  });

  it("takes nothing begun while the device still sounds the question's end for an answer", async () => {
    await b.utters("Merge ticket 234.", merge);
    b.sounds();
    await readToTheEnd();
    await b.utters("Yes.");
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question?.text).toBe("Merge ticket 234. Yes.");
  });

  it("takes nothing begun while it is read for an answer", async () => {
    await b.utters("Merge ticket 234.", merge);
    b.sounds();
    await b.utters("Yes.");
    expect(b.chat.sent).toEqual([]);
  });

  it("reads out the whole of a long message, as a yes sends all of it", async () => {
    const long = "Merge ticket 234 once the checks have passed, then tell the reviewers on the pull request and close the epic.";
    await b.utters(long, merge);
    expect(b.announced).toEqual([`You said: ${long.slice(0, -1)}. There is no ticket 234. Is that right?`]);
  });

  it("reads a message too long for one announcement in parts, and listens once the last has been heard", async () => {
    const long = Array.from({ length: 6 }, (_, i) => `Step ${i + 1} is to merge ticket 234 once its checks have passed.`).join(" ");
    await b.utters(long, merge);
    const parts = b.announced;
    expect(parts.length).toBeGreaterThan(1);
    expect(parts.every(part => new TextEncoder().encode(part).length <= 200)).toBe(true);
    expect(parts.join(" ")).toBe(`You said: ${long.slice(0, -1)}. Is that right?`);
    const ids = b.stream.sent.flatMap(m => m.kind === "speak" ? [m.playbackId] : []);
    b.sounds();
    for (const playbackId of ids.slice(0, -1)) await b.stream.receive({ kind: "playback_ended", playbackId, reason: "finished", failure: "" }); // oxlint-disable-line no-await-in-loop -- one after another
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.isHeard()).toBe(false);
    await readToTheEnd();
    expect(b.isHeard()).toBe(false);
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.microphones).toBe(1);
    await b.utters("Yes.");
    expect(b.chat.sent.map(p => p.text)).toEqual([long]);
  });

  it("can be answered with no", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    await b.utters("No.");
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(b.chat.sent).toEqual([]);
  });

  it("is asked once more of an unclear answer, and nothing is heard until that has been read too", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    await b.utters("Yes.", [{ words: "Yes", reason: "unclear" }]);
    expect(b.announced.at(-1)).toBe("I didn’t catch that. Is it right?");
    expect(b.isHeard()).toBe(false);
    await heard();
    expect(b.microphones).toBe(1);
    await b.utters("Yes.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Merge ticket 234."]);
  });

  it("isn't answered by a voice much quieter than the user's", async () => {
    await b.utters("Fix it.", [], -26);
    await b.utters("Merge ticket 234.", merge, -26);
    await heard();
    await b.utters("Yes.", [], -45);
    expect(b.chat.sent.map(p => p.text)).toEqual(["Fix it."]);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect(b.state.notice).toContain("much quieter than you");
    await b.utters("Yes.", [], -26);
    expect(b.chat.sent.map(p => p.text)).toEqual(["Fix it.", "Merge ticket 234."]);
  });

  it("takes no notice of a sound with no words in it", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    await b.utters("");
    expect(b.announced).toHaveLength(1);
    expect(b.state.notice).toBeUndefined();
    expect(b.microphones).toBe(1);
  });

  it("isn't answered by too little speech to be sure of", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    await b.utters("Yes.", [{ words: "Yes.", reason: "brief" }]);
    expect(b.chat.sent).toEqual([]);
    expect(b.state.notice).toContain("too short");
    expect(b.announced).toHaveLength(1);
  });

  it("listens for the answer at once when it won't be read out", async () => {
    b.desk.personalise({ quietHours: "00:00-23:59" });
    await b.utters("Merge ticket 234.", merge);
    expect(b.announced).toEqual([]);
    expect(b.microphones).toBe(1);
    await b.utters("Yes.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Merge ticket 234."]);
  });

  it("listens for the answer once a reading that failed has stopped", async () => {
    await b.utters("Merge ticket 234.", merge);
    b.sounds();
    await readToTheEnd("failed");
    expect(b.isHeard()).toBe(false);
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.microphones).toBe(1);
  });

  it("about a chat to go to takes a name for an answer", async () => {
    await b.utters("Open the slop chat");
    expect(b.announced).toEqual(["Which one? First, Slop Voice planning. Second, Slop Factory review."]);
    expect(b.isHeard()).toBe(false);
    await heard();
    await b.utters("The first one.");
    expect(b.shown).toEqual(["8"]);
  });

  it("about a ticket with no chat starts one on a yes", async () => {
    b.tickets["240"] = "Tidy the logs";
    await b.utters("Switch to the chat for ticket 240.");
    expect(b.announced.at(-1)).toBe("There is no conversation for ticket 240 yet. Start one?");
    await heard();
    await b.utters("Yes.");
    expect(b.chat.created).toMatchObject([{ scope: { kind: "ticket", target: "240" } }]);
  });

  it("about where to send it reads the words to be sent", async () => {
    await b.starts();
    await b.ends();
    b.desk.select("8");
    await b.settle();
    await b.written("Run the tests.");
    expect(b.announced).toEqual(["Now in Slop Voice planning.", "You said: Run the tests. That was to Review component. Send it there?"]);
    const arrival = b.stream.sent.find(m => m.kind === "speak" && m.text.startsWith("Now in"));
    await b.stream.receive({ kind: "playback_ended", playbackId: arrival?.kind === "speak" ? arrival.playbackId : "", reason: "finished", failure: "" });
    await heard();
    await b.utters("Yes.");
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "Run the tests." }]);
  });

  it("isn't answered aloud when it can only be answered on screen", async () => {
    b.chat.answers = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))];
    await b.utters("Only once.");
    expect(b.state.question).toMatchObject({ why: "unknown", aloud: false });
    expect(b.microphones).toBe(0);
  });

  it("about cancelling a turn is answered on screen alone", async () => {
    b.chat.update({ working: true, turn: "10" });
    await b.utters("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
    expect(b.state.doubtfulCancel).toBeDefined();
    expect(b.microphones).toBe(0);
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.microphones).toBe(0);
    expect(b.chat.cancelled).toEqual([]);
  });

  it("isn't listened for while the page says something else", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    expect(b.microphones).toBe(1);
    b.desk.readAloud(b.state.messages[0].id);
    expect(b.isHeard()).toBe(false);
    await b.stream.receive({ kind: "playback_ended", playbackId: b.sounds(), reason: "finished", failure: "" });
    await b.settle();
    expect(b.microphones).toBe(1);
  });

  // A phone that lets go of the microphone may lose the sound that follows.
  it("is read with the same microphone open that hears the answer", async () => {
    await b.utters("Open the slop chat");
    expect(b.isHeard()).toBe(false);
    await heard();
    expect(b.isHeard()).toBe(true);
    expect(b.microphones).toBe(1);
    expect(b.microphonesOpened).toBe(1);
  });

  it("drops what the microphone gives late, once it has been heard", async () => {
    await b.utters("Open the slop chat");
    await heard();
    const { length } = b.stream.sent;
    b.hear();
    expect(b.stream.sent).toHaveLength(length);
  });

  it("lets go of the microphone if muted or put out of sight while it is read", async () => {
    await b.utters("Open the slop chat");
    expect(b.microphones).toBe(1);
    b.desk.setAway(true);
    expect(b.microphones).toBe(0);
    b.desk.setAway(false);
    await heard();
    expect(b.microphones).toBe(1);
    b.desk.readAloud(b.state.messages[0].id);
    b.desk.mute(true);
    expect(b.microphones).toBe(0);
  });

  it("is still not heard while muted", async () => {
    await b.utters("Merge ticket 234.", merge);
    b.desk.mute(true);
    await heard();
    expect(b.microphones).toBe(0);
    b.desk.mute(false);
    await b.settle();
    expect(b.microphones).toBe(1);
  });
});

describe("a switch said without “chat”", () => {
  // What the page waits for the rest of a command.
  const WAIT_MS = 1000;
  beforeEach(() => { b.chat.add({ id: "10", title: "Long job" }); });

  it("asks about a near name, and a yes goes there with nothing sent", async () => {
    await b.utters("Switch to the long job cat.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.command?.ask).toMatchObject({ kind: "near", choices: [{ id: "10" }] });
    expect(b.announced).toEqual(["No conversation is called long job cat. Did you mean Long job?"]);
    await heard();
    await b.utters("Yes.");
    expect(b.shown).toEqual(["10"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("goes to a chat by its own name once nothing more is said", async () => {
    await b.utters("Switch to the long job.");
    expect(b.shown).toEqual([]);
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.shown).toEqual(["10"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("waits for the rest that a pause cut off, and sends none of it", async () => {
    await b.utters("Switch to the long job.");
    await vi.advanceTimersByTimeAsync(WAIT_MS / 2);
    await b.utters("Chat.");
    expect(b.shown).toEqual(["10"]);
    expect(b.chat.sent).toEqual([]);
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.shown).toEqual(["10"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("takes what follows its beginning as the name", async () => {
    await b.utters("Switch to the");
    await b.utters("long jog.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.command?.ask).toMatchObject({ kind: "near", choices: [{ id: "10" }] });
    expect(b.chat.sent).toEqual([]);
  });

  it("does nothing with only its beginning", async () => {
    await b.utters("Switch to the");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.notice).toBe("“Switch to the” sounded unfinished, so nothing was done. Say all of it again.");
    expect(b.chat.sent).toEqual([]);
    expect(b.shown).toEqual([]);
  });

  it("is for the agent when no chat is called anything like it", async () => {
    await b.utters("Go to the docs and fix the link.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.chat.sent.map(p => p.text)).toEqual(["Go to the docs and fix the link."]);
    expect(b.state.command).toBeUndefined();
    expect(b.shown).toEqual([]);
  });
});
