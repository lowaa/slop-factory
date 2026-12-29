import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Doubt } from "@slop-factory/voice";
import { reply, said, VoiceBench } from "../test/voice";
import { heardOut, LAG_MS } from "../test/voice_clock";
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
const heard = () => heardOut(b);
const replies = () => b.stream.sent.flatMap(m => m.kind === "speak" && m.source === "reply" ? [m.playbackId] : []);

// Set so that nothing said over speech is heard, not even "stop".
describe("a question read out hands-free", () => {
  beforeEach(() => { b.desk.personalise({ sensitivity: "off" }); });

  it("is answered aloud once it has been heard to its end", async () => {
    await b.utters("Merge ticket 234.", merge);
    expect(b.announced).toEqual(["You said: Merge ticket 234. There is no ticket 234. Is that right?"]);
    b.sounds();
    expect(b.isHeard()).toBe(false);
    expect(b.microphones).toBe(1);
    await b.endsQuestion();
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
    await b.endsQuestion();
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
    for (const playbackId of ids.slice(0, -1)) await b.finishes(playbackId); // oxlint-disable-line no-await-in-loop -- one after another
    await vi.advanceTimersByTimeAsync(LAG_MS);
    expect(b.isHeard()).toBe(false);
    await b.endsQuestion();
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
    expect(b.announced.at(-1)).toBe("That wasn’t clear enough to be sure of. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?");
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
    expect(b.announced.at(-1)).toMatch(/^That was much quieter than you usually are\. .*Say “send”/);
    await heard();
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
    expect(b.announced.at(-1)).toBe("That was too short to be sure of. You said: Merge ticket 234. Say “send”, “discard” or the right number. What would you like to do?");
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
    await b.endsQuestion("failed");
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

  it("about a chat to go to takes a name too short to be sure of, though nothing else that short", async () => {
    b.chat.add({ id: "10", title: "Tea" });
    b.chat.add({ id: "11", title: "Team" });
    await b.utters("Switch to the teas chat.");
    expect(b.state.command?.ask).toMatchObject({ kind: "near", choices: [{ id: "10" }, { id: "11" }] });
    await heard();
    for (const [words, told] of [["Mm.", 1], ["Yes.", 2]] as const) {
      await b.utters(words, [{ words, reason: "brief" }]); // oxlint-disable-line no-await-in-loop -- said in turn
      expect(b.state.notice).toContain("too short");
      expect(b.announced).toHaveLength(told);
    }
    await heard();
    expect(b.shown).toEqual([]);
    await b.utters("T.", [{ words: "T.", reason: "brief" }]);
    expect(b.shown).toEqual(["10"]);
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
    await b.finishes(arrival?.kind === "speak" ? arrival.playbackId : "");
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

  it("about cancelling a turn is answered once it has been heard", async () => {
    b.chat.update({ working: true, turn: "10" });
    await b.utters("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
    expect(b.state.doubtfulCancel).toMatchObject({ aloud: true });
    expect(b.announced).toEqual(["Cancel the turn?"]);
    expect(b.isHeard()).toBe(false);
    await heard();
    expect(b.isHeard()).toBe(true);
    expect(b.chat.cancelled).toEqual([]);
  });

  it("isn't listened for while the page says something else", async () => {
    await b.utters("Merge ticket 234.", merge);
    await heard();
    expect(b.microphones).toBe(1);
    b.desk.readAloud(b.state.messages[0].id);
    expect(b.isHeard()).toBe(false);
    await b.finishes(b.sounds());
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

// The user talks over what is being read, which gives way to them.
async function over(text: string, levelDb?: number) {
  const playback = b.sounds();
  expect(b.isHeard()).toBe(true);
  await b.starts(playback);
  await vi.advanceTimersByTimeAsync(LAG_MS);
  await b.ends();
  await b.written(text, [], levelDb);
}

// They talk over a question about ticket 47, with a reply behind it.
async function overBoth(text: string) {
  const asked = b.sounds();
  b.chat.update({}, [reply("11", "10", "Done.")]);
  await b.settle();
  expect(b.announced.at(-1)).toContain("ticket 47?");
  expect(b.spoken).toEqual(["Done."]);
  expect(b.isHeard()).toBe(true);
  const { length } = b.stream.sent;
  await b.starts(asked);
  await vi.advanceTimersByTimeAsync(LAG_MS);
  expect(b.isHeard()).toBe(true); // to the end of what they say
  await b.ends();
  expect(b.stream.sent.slice(length).map(({ kind }) => kind)).not.toContain("discard_input");
  await b.written(text);
}

describe("stopping a question as it is read", () => {
  const which = "Which one? First, Slop Voice planning. Second, Slop Factory review.";
  const ofList = which.replace("one", "chat");
  it.each(["Cancel.", "Stop.", "Be quiet."])("drops one about a chat: %s", async words => {
    await b.utters("Open the slop chat");
    await over(words);
    expect(b.state.command).toBeUndefined();
    expect(b.announced).toEqual([which]);
    expect(b.chat.sent).toEqual([]);
    expect(b.isHeard()).toBe(true);
  });

  it.each([
    "Switch to another chat.", "Switch to a different chat.", "Switch to some other chat.", "Switch to one of my other chats.",
  ])("drops one about any other chat at a “cancel”: %s", async words => {
    await b.utters(words);
    expect(b.announced).toEqual([ofList]);
    await over("Cancel.");
    expect(b.state.command).toBeUndefined();
    expect(b.announced).toEqual([ofList]);
    expect(b.shown).toEqual(["list", "chat"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("drops one about sending, and sends nothing", async () => {
    await b.utters("Merge ticket 234.", merge);
    await over("Cancel.");
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(b.chat.sent).toEqual([]);
  });

  it("takes nothing that is heard over it for how loud the user is", async () => {
    await b.utters("Open the slop chat", [], -30);
    await over("Which one?", 0);
    await heard();
    await b.utters("The first one.", [], -30);
    expect(b.state.notice).toBeUndefined();
    expect(b.shown).toHaveLength(1);
  });

  it.each(["Yes.", "No.", "The first one.", "Slop Voice planning.", "First.", ""])("takes nothing else for an answer, and reads it again with nothing heard: %j", async words => {
    await b.utters("Open the slop chat");
    await over(words);
    expect(b.shown).toEqual([]);
    expect(b.state.command).toBeDefined();
    expect(b.announced).toEqual([which, which]);
    b.sounds();
    expect(b.isHeard()).toBe(false);
    await heard();
    expect(b.isHeard()).toBe(true);
    await b.utters("The first one.");
    expect(b.shown).toEqual(["8"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("isn't ready for a yes until all of it was read, though it was cut short", async () => {
    await b.utters("Merge ticket 234.", merge);
    const playback = b.sounds();
    await b.starts(playback);
    await b.ends();
    await vi.advanceTimersByTimeAsync(LAG_MS);
    await b.starts();
    await b.ends();
    await b.written("Mm.");
    await b.written("Yes.");
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
  });

  it("isn't done by a voice further away", async () => {
    await b.utters("Fix it.", [], -26);
    await b.utters("Open the slop chat", [], -26);
    await over("Cancel.", -45);
    expect(b.state.command).toBeDefined();
  });

  // The question itself stays open, as "stop" is then for all that is being said.
  describe("with a reply that waits behind it", () => {
    beforeEach(async () => {
      await b.utters("Go.");
      await b.utters("Open the chat for ticket 47.", [{ words: "47", reason: "critical" }]);
    });

    it.each(["Stop.", "Cancel."])("drops it, and silences both: %s", async words => {
      await overBoth(words);
      expect(b.state).toMatchObject({ speaking: false, command: undefined });
      expect(b.chat.sent.map(p => p.text)).toEqual(["Go."]);
    });

    it.each(["Yes.", ""])("still reads the reply, and then it again, at anything else: %j", async words => {
      await overBoth(words);
      expect(b.announced.at(-2)).toBe(b.announced.at(-1));
      expect(b.state.command).toBeDefined();
      expect(b.state.reading).toBe(true);
      expect(b.stream.sent).not.toContainEqual({ kind: "stop_playback", playbackId: replies()[0] });
      expect(b.isHeard()).toBe(false); // the reply is no question
      await b.finishes(replies()[0]);
      await heard();
      await b.utters("Yes.");
      expect(b.state.command).toBeUndefined();
    });
  });

  it("can't be done if the question's own words may be heard as that", async () => {
    b.chat.add({ id: "10", title: "Slop cancellations" });
    await b.utters("Open the slop chat");
    expect(b.announced).toHaveLength(1);
    b.sounds();
    expect(b.isHeard()).toBe(false);
  });

  it("reads it again if what was said over it can't be written down, or is muted", async () => {
    await b.utters("Open the slop chat");
    await b.starts(b.sounds());
    await b.ends();
    await b.isntWrittenDown();
    await b.settle();
    expect(b.announced).toEqual([which, which]);
    await heard();
    expect(b.isHeard()).toBe(true);
    await b.utters("No.");
    await b.utters("Open the slop chat");
    await b.starts(b.sounds());
    b.desk.mute(true);
    await b.settle();
    expect(b.announced).toHaveLength(4);
  });

  it("leaves a question alone that was answered on screen meanwhile", async () => {
    await b.utters("Open the slop chat");
    await b.starts(b.sounds());
    await b.ends();
    b.desk.dropCommand(b.state.command!.key);
    await b.written("Cancel.");
    expect(b.announced).toEqual([which]);
    expect(b.chat.sent).toEqual([]);
  });

  describe("once the question is gone", () => {
    const told = "You said “And test it.” while a question was read, so it wasn’t sent.";

    it.each([
      ["a no", ({ key }: { key: number }) => { b.desk.forget(key); }, []],
      ["a yes", ({ key, text }: { key: number; text: string }) => { b.desk.answer(key, text); }, ["Merge ticket 234."]],
      ["going elsewhere", () => { b.desk.select("8"); }, []],
    ])("says that what was said over it wasn't sent, after %s on screen", async (_, ends, sent) => {
      ends(await talksOver());
      await b.settle();
      await b.written("And test it.");
      expect(b.state).toMatchObject({ question: undefined, notice: told, held: [], unsent: [] });
      expect(b.chat.sent.map(({ text }) => text)).toEqual(sent);
    });

    it("still says so when the chat gone to opens after that", async () => {
      await talksOver();
      b.desk.select("8");
      await b.written("And test it.");
      await b.settle();
      expect(b.state).toMatchObject({ chat: { id: "8" }, notice: told });
    });

    it("says that a late “cancel” did nothing", async () => {
      const { key, text } = await talksOver();
      b.desk.answer(key, text);
      await b.settle();
      await b.written("Cancel.");
      expect(b.state.notice).toContain("already settled");
      expect(b.chat.sent).toHaveLength(1);
    });

    it.each(["Merge ticket 234.", ""])("says nothing of its own words, or of none: %j", async words => {
      const { key } = await talksOver();
      b.desk.forget(key);
      await b.settle();
      const { notice } = b.state;
      await b.written(words);
      expect(b.state.notice).toBe(notice);
    });
  });
});

async function talksOver() {
  await b.utters("Merge ticket 234.", merge);
  await b.starts(b.sounds());
  await b.ends();
  return b.state.question!;
}

const held = () => b.state.held.map(({ text, why }) => `${why}: ${text}`);
const texts = () => b.chat.sent.map(({ text }) => text);
const asks = (text: string) => { b.chat.update({}, [reply("3", "1", text)]); };

async function answers(answer: string) {
  await b.utters("Merge ticket 234.", merge);
  await heard();
  await b.utters(answer);
}

// The next prompt sent is answered with its message's ID only when told to.
function answersLate() {
  let done: (sent: { message: string }) => void;
  b.chat.answers = [() => new Promise(resolve => { done = resolve; })];
  return (message: string) => done({ message });
}

describe("a “yes” or “no” said again after the answer", () => {
  let now: number;
  beforeEach(() => {
    now = 100_000;
    vi.spyOn(performance, "now").mockImplementation(() => now);
    b.chat.add({ id: "10", title: "Long job" });
  });
  afterEach(() => { vi.restoreAllMocks(); });

  it("is held back in the chat that the answer went to, and sent at a tap", async () => {
    await b.utters("Switch to the long job cat.");
    await vi.advanceTimersByTimeAsync(1000);
    await heard();
    await b.utters("Yes.");
    expect(b.shown).toEqual(["10"]);
    now += 7000;
    await b.utters("Yes.");
    expect(b.chat.sent).toEqual([]);
    expect(held()).toEqual(["repeated: Yes."]);
    expect(b.microphones).toBe(1);

    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ chat: "10", text: "Yes." }]);
    expect(held()).toEqual([]);
  });

  it("is held back however often it is said", async () => {
    await answers("No.");
    for (const words of ["No.", "No, no.", "No."]) {
      now += 14_000;
      await b.utters(words); // oxlint-disable-line no-await-in-loop -- said in turn
    }
    expect(b.chat.sent).toEqual([]);
    expect(held()).toEqual(["repeated: No.", "repeated: No, no.", "repeated: No."]);
  });

  it("adds nothing to what the answer sent", async () => {
    await answers("Yes.");
    await b.utters("Yes.");
    expect(texts()).toEqual(["Merge ticket 234."]);
    expect(held()).toEqual(["repeated: Yes."]);
  });

  it("is for the agent later on", async () => {
    await answers("No.");
    now += 15_000;
    await b.utters("No.");
    expect(texts()).toEqual(["No."]);
    expect(held()).toEqual([]);
  });

  it("is for the agent if nothing was asked, or the answer wasn't clear", async () => {
    await b.utters("Yes.");
    expect(texts()).toEqual(["Yes."]);
    await b.utters("Merge ticket 234.", merge);
    await heard();
    await b.utters("Perhaps.");
    b.desk.forget(b.state.question!.key);
    await b.settle();
    await b.utters("No.");
    expect(texts()).toEqual(["Yes.", "No."]);
  });

  it.each(["Shall I merge it?", "**Shall I merge it?** I can wait."])("is for the agent if it asked: %s", async question => {
    await answers("No.");
    asks(question);
    await b.utters("Yes.");
    expect(texts()).toEqual(["Yes."]);
    expect(held()).toEqual([]);
  });

  it("is held back if the user has replied to what the agent asked", async () => {
    asks("Shall I merge it?");
    await answers("Yes.");
    b.chat.update({}, [said("10", "Merge ticket 234.")]);
    await b.utters("Yes.");
    expect(texts()).toEqual(["Merge ticket 234."]);
    expect(held()).toEqual(["repeated: Yes."]);
  });

  it("is held back before the page is told of that reply", async () => {
    asks("Shall I merge it?");
    await answers("Yes.");
    await b.utters("Yes.");
    expect(texts()).toEqual(["Merge ticket 234."]);
    expect(held()).toEqual(["repeated: Yes."]);
  });

  it("is held back while that reply is on its way", async () => {
    asks("Shall I merge it?");
    const arrive = answersLate();
    await answers("Yes.");
    await b.utters("Yes.");
    arrive("10");
    await b.settle();
    expect(texts()).toEqual(["Merge ticket 234."]);
    expect(held()).toEqual(["repeated: Yes."]);
  });

  it("is for the agent if it asked something new before the reply was known to have arrived", async () => {
    const arrive = answersLate();
    await answers("Yes.");
    b.chat.update({}, [said("10", "Merge ticket 234."), reply("11", "10", "Squash it?")]);
    arrive("10");
    await b.settle();
    await b.utters("Yes.");
    expect(texts()).toEqual(["Merge ticket 234.", "Yes."]);
  });

  it("is held back if the agent only gave a link", async () => {
    asks("It is at https://example.com/?page=2 now.");
    await answers("No.");
    await b.utters("No.");
    expect(b.chat.sent).toEqual([]);
  });

  it("is sent with what follows it after a pause", async () => {
    await answers("No.");
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("No.");
    await b.ends();
    await b.written("Run the tests first.");
    expect(texts()).toEqual(["No. Run the tests first."]);
    expect(held()).toEqual([]);
  });

  it("doesn't hold back anything else", async () => {
    await answers("No.");
    await b.utters("Yes, and run the tests.");
    expect(texts()).toEqual(["Yes, and run the tests."]);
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

  it("waits for a chat's new name, and for the rest of it", async () => {
    await b.utters("Call this chat");
    await b.utters("release");
    expect(b.chat.renamed).toEqual([]);
    await b.utters("planning.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.chat.renamed).toEqual([{ chat: "7", title: "Release planning" }]);
    expect(b.chat.sent).toEqual([]);
  });

  it("doesn't rename a chat without a name", async () => {
    await b.utters("Rename this chat to");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.notice).toBe("“Rename this chat to” sounded unfinished, so nothing was done. Say all of it again.");
    expect([b.chat.renamed, b.chat.sent]).toEqual([[], []]);
  });

  it("does nothing with only its beginning", async () => {
    await b.utters("Switch to the");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.notice).toBe("“Switch to the” sounded unfinished, so nothing was done. Say all of it again.");
    expect(b.chat.sent).toEqual([]);
    expect(b.shown).toEqual([]);
  });

  it("is given up without a word when the user goes to another chat first", async () => {
    await b.utters("Switch to the");
    b.desk.select("10");
    await b.settle();
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.notice).toBeUndefined();
    expect(b.chat.sent).toEqual([]);
    expect(b.shown).toEqual([]);
  });

  it.each(["Switch to long jog.", "Call this chat Garden."])("is told of when it is given up with what was said right after it: %s", async command => {
    await b.utters(command);
    await b.utters("Check the tests.");
    b.desk.select("8");
    await b.settle();
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect([b.chat.sent, b.chat.renamed, b.shown]).toEqual([[], [], []]);
    const notDone = `You said “${command} Check the tests.” and have moved since, so nothing was done.`;
    expect(b.state.notice).toBe(notDone);
    expect(b.announced).toEqual(["Now in Slop Voice planning.", notDone]);
    expect([b.state.question, b.state.command, ...b.state.held, ...b.state.unsent]).toEqual([undefined, undefined]);
  });

  it("is told of when it was a new name, given up by itself", async () => {
    await b.utters("Call this chat Garden.");
    b.desk.select("8");
    await b.settle();
    expect(b.chat.renamed).toEqual([]);
    expect(b.announced).toEqual(["Now in Slop Voice planning.", "You said “Call this chat Garden.” and have moved since, so nothing was done."]);
  });

  it("is told of with what followed it when the user goes elsewhere while the chat is looked for", async () => {
    const come = listsLate();
    await b.utters("Switch to long jog.");
    await b.utters("Check the tests.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.state.seeking).toBe(true);
    b.desk.select("8");
    await come();
    expect([b.chat.sent, b.shown]).toEqual([[], []]);
    expect(b.announced).toEqual(["Now in Slop Voice planning.", "You said “Switch to long jog. Check the tests.” and have moved since, so nothing was done."]);
  });

  it("is for the agent when no chat is called anything like it", async () => {
    await b.utters("Go to the docs and fix the link.");
    await vi.advanceTimersByTimeAsync(WAIT_MS);
    expect(b.chat.sent.map(p => p.text)).toEqual(["Go to the docs and fix the link."]);
    expect(b.state.command).toBeUndefined();
    expect(b.shown).toEqual([]);
  });
});

const add = (...ids: string[]) => { for (const id of ids) b.chat.add({ id, title: `Voice chat, 8:${id}` }); };

// The list of chats comes only when told to.
function listsLate() {
  const list = b.chat.list.bind(b.chat);
  let come!: () => void;
  const coming = new Promise<void>(resolve => { come = resolve; });
  b.chat.list = query => coming.then(() => list(query));
  return () => {
    come();
    return b.settle();
  };
}

describe("“the second one” after asking for another chat", () => {
  let now: number;
  const which = "Which one? First, Voice chat, 8:01. Second, Voice chat, 8:02.";
  beforeEach(() => {
    now = 100_000;
    vi.spyOn(performance, "now").mockImplementation(() => now);
    b.chat.recent = [];
  });
  afterEach(() => { vi.restoreAllMocks(); });

  it.each(["The second one.", "Switch to the second one.", "Go to the second one", "Open the second one.", "Go to the second voice chat."])("goes there once it was asked: %s", async words => {
    add("01", "02");
    await b.utters("Switch to the voice chat.");
    expect(b.announced).toEqual([which]);
    await heard();
    await b.utters(words);
    expect(b.shown).toEqual(["02"]);
    expect(texts()).toEqual([]);
  });

  it("is asked about if it was begun before the first was written down", async () => {
    add("01", "02");
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Switch to the voice chat.");
    await b.ends();
    await b.written("The second one.");
    await vi.advanceTimersByTimeAsync(1000);
    expect(texts()).toEqual([]);
    expect(b.announced).toEqual([which]);
    await heard();
    await b.utters("The second one.");
    expect(b.shown).toEqual(["02"]);
  });

  it.each(["The second one.", "Switch to the second one."])("is held back while the chats are looked for: %s", async words => {
    add("01", "02");
    asks("Which of the two?");
    const come = listsLate();
    await b.utters("Switch to the voice chat.");
    await b.utters(words);
    await vi.advanceTimersByTimeAsync(1000);
    expect(held()).toEqual([`choice: ${words}`]);
    await come();
    expect(texts()).toEqual([]);
    expect(b.announced.at(-1)).toBe(which);
  });

  it("is held back if it was begun before the question was heard", async () => {
    add("01", "02");
    const come = listsLate();
    await b.utters("Switch to the voice chat.");
    await b.starts();
    await come();
    await b.ends();
    await b.written("The second one.");
    expect(texts()).toEqual([]);
    expect(held()).toEqual(["choice: The second one."]);
    await heard();
    await b.utters("The first one.");
    expect(b.shown).toEqual(["01"]);
  });

  it("is held back where there was only one to go to, and sent at a tap", async () => {
    add("01");
    await b.utters("Switch to the voice chat.");
    expect(b.shown).toEqual(["01"]);
    now += 29_000;
    await b.utters("The second one.");
    expect(texts()).toEqual([]);
    expect(held()).toEqual(["choice: The second one."]);
    b.desk.sendHeld(b.state.held[0].key);
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ chat: "01", text: "The second one." }]);
  });

  it("is asked about aloud each time it can't be read, and still picks one", async () => {
    add("01", "02");
    await b.utters("Switch to the voice chat.");
    const ending = "What would you like to do?";
    for (const [words, last] of [["The one from this morning.", ending], ["The one I just had.", ending], ["That one there.", "Say “help” to hear what I asked. I’ll wait until you are ready."]]) {
      const { length } = b.announced;
      /* oxlint-disable no-await-in-loop -- said in turn */
      await heard();
      await b.utters(words);
      expect(b.announced.slice(length)).toEqual([`I didn’t catch that. Which conversation? Say its name, “the first one”, “leave it” or “send as a message”. ${last}`]);
      /* oxlint-enable no-await-in-loop */
    }
    await heard();
    await b.utters("The second one.");
    expect(b.shown).toEqual(["02"]);
    expect(texts()).toEqual([]);
  });

  it.each([
    ["no", () => b.utters("No."), []],
    ["a tap", async () => { b.desk.dropCommand(b.state.command!.key); }, []],
    ["sending the switch as a message", async () => { b.desk.sendCommandAsMessage(b.state.command!.key); }, ["Switch to the voice chat."]],
  ])("is held back once the question was closed by %s", async (_, close, sentThen) => {
    add("01", "02");
    await b.utters("Switch to the voice chat.");
    await heard();
    now += 60_000;
    await close();
    await b.settle();
    now += 15_000;
    await b.utters("Go to the second one.");
    expect(texts()).toEqual(sentThen);
    expect(held()).toEqual(["choice: Go to the second one."]);
  });

  it("is for the agent later on, or once the user has said something else", async () => {
    add("01");
    await b.utters("Switch to the voice chat.");
    now += 30_000;
    await b.utters("The second one.");
    expect(texts()).toEqual(["The second one."]);
    await b.utters("Switch to the voice chat.");
    await b.utters("List two ways to do it.");
    await b.utters("The first one.");
    expect(texts()).toEqual(["The second one.", "List two ways to do it.", "The first one."]);
    expect(held()).toEqual([]);
  });

  it("is for the agent if it had asked", async () => {
    add("01");
    b.chat.snapshots["01"].messages = [reply("5", "4", "Which of the two?")];
    await b.utters("Switch to the voice chat.");
    await b.utters("The second one.");
    expect(b.chat.sent).toMatchObject([{ chat: "01", text: "The second one." }]);
  });

  it("is for the agent while the page does something else than a switch", async () => {
    b.ticketsFound = new Promise(() => { /* still asked for */ });
    await b.utters("Which chat is this?");
    expect(b.state.seeking).toBe(true);
    await b.utters("The second one.");
    expect(texts()).toEqual(["The second one."]);
  });

  it("is for the agent in the chat that the user had moved to before the switch was written down", async () => {
    add("01", "02");
    await b.starts();
    await b.ends();
    b.desk.select("01");
    await b.settle();
    await b.written("Switch to the voice chat.");
    expect(b.state.notice).toContain("have moved since");
    await b.utters("The second one.");
    expect(b.chat.sent).toMatchObject([{ chat: "01", text: "The second one." }]);
  });

  it("isn't asked for where there is nothing to choose from", async () => {
    await b.utters("Switch to the voice chat.");
    await heard();
    await b.utters("The one from this morning.");
    expect(b.announced.at(-1)).toBe("I didn’t catch that. Which conversation? Say “leave it” or “send as a message”. What would you like to do?");
    await heard();
    await b.utters("Cancel.");
    expect(b.state.command).toBeUndefined();
    expect(texts()).toEqual([]);
  });

  it("is for the agent after a switch that was work for it", async () => {
    await b.utters("Switch to the new API.");
    await vi.advanceTimersByTimeAsync(1000);
    await b.utters("The second one.");
    expect(texts()).toEqual(["Switch to the new API.", "The second one."]);
  });
});

describe.each([["while it is read", false], ["once it is answered aloud", true], ["in the middle of the answer", "talking"]] as const)("a question that is open hands-free, %s", (_, until) => {
  const asked = "You said: Merge ticket 234. There is no ticket 234. Is that right?";

  beforeEach(async () => {
    await b.utters("Fix the bug.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix the bug.")]);
    await b.utters("Merge ticket 234.", [{ words: "234", reason: "critical" }]);
    if (until) await heardOut(b);
    else b.sounds();
    if (until === "talking") {
      b.isHeard();
      await b.starts();
    }
    expect(b.announced).toEqual([asked]);
  });

  it("stays as it is when a reply comes, which is read after the answer", async () => {
    const { question, talk } = b.state;
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    await b.settle();
    expect(b.state).toMatchObject({ question, talk });
    expect(b.spoken).toEqual([]);
    b.desk.forget(question!.key);
    await b.settle();
    expect(b.spoken).toEqual(["Fixed."]);
  });

  it("is for the screen alone once Slop Voice is lost", async () => {
    await b.loses();
    expect(b.state).toMatchObject({ hands: undefined, talk: "off", voice: "lost", question: { text: "Merge ticket 234.", aloud: false } });
    expect(b.chat.sent).toHaveLength(1);
    b.desk.answer(b.state.question!.key, b.state.question!.text);
    await b.settle();
    expect(b.chat.sent.at(-1)).toMatchObject({ text: "Merge ticket 234." });
  });

  it("can be answered with the button after hands-free", async () => {
    b.desk.endHandsFree();
    await b.connect();
    expect(b.state).toMatchObject({ hands: undefined, question: { aloud: true } });
    await b.say("Yes.");
    expect(b.chat.sent.at(-1)).toMatchObject({ text: "Merge ticket 234." });
  });

  it("is left with its chat, and asked again there", async () => {
    b.chat.add({ id: "8", title: "Another" });
    b.desk.select("8");
    await b.settle();
    expect(b.state.question).toBeUndefined();
    expect(b.chat.sent).toHaveLength(1);
    b.desk.select("7");
    await b.settle();
    expect(b.state.question).toMatchObject({ text: "Merge ticket 234.", aloud: true });
    expect(b.announced.at(-1)).toBe(asked);
  });
});
