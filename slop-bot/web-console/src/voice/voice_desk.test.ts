import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { earlier, idle, reply, said, VoiceBench } from "../test/voice";
import { canStartHandsFree, canTalk, canUndoName, isForVoice } from "./desk";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
beforeEach(() => { b = new VoiceBench(); });
afterEach(() => { b.desk.leave(); });

const refuse = (reason: VoiceChatError["reason"]) => () => Promise.reject(new VoiceChatError("refused", reason));
const uncertain = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
const merge = [{ words: "234", reason: "critical" as const }];

function hanging() {
  let answer!: (message: string) => void;
  let fail!: (error: Error) => void;
  const wait = () => new Promise<{ message: string }>((resolve, reject) => {
    answer = message => resolve({ message });
    fail = reject;
  });
  return { wait, answer: (message: string) => answer(message), fail: (error: Error) => fail(error) };
}

describe("a spoken turn", () => {
  it("goes from a hold to a prompt to a reply read aloud, with the history kept", async () => {
    await b.enter();
    expect(b.microphones).toBe(0);
    expect(b.stream.sent).toEqual([]);
    expect(b.stream.reason).toBe("first");
    await b.hold();
    expect(b.microphones).toBe(1);
    expect(b.state.talk).toBe("listening");
    expect(b.desk.level.snapshot()).toBeGreaterThan(0.5);
    b.desk.release();
    expect(b.microphones).toBe(0);
    expect(b.desk.level.snapshot()).toBe(0);
    expect(b.state.transcribing).toBe(true);
    await b.written(" Fix the last two. ");
    expect(b.state.transcribing).toBe(false);
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "Fix the last two.", action: "start" }]);
    const prompt = said("10", "Fix the last two.", b.chat.sent[0].requestId);
    b.chat.update({ working: true, turn: "10" }, [prompt]);
    b.chat.update({ working: true, turn: "10" }, [reply("11", "10", "Looking.")]);
    b.chat.update({ working: true, turn: "10" }, [reply("12", "10", "Both are fixed.")]);
    expect(b.spoken).toEqual([]);
    b.chat.update({});
    expect(b.spoken).toEqual(["Both are fixed."]);
    expect(b.state.speaking).toBe(true);
    expect(b.state.messages.map(m => m.id)).toEqual(["1", "2", "10", "11", "12"]);
    b.chat.update({});
    expect(b.spoken).toHaveLength(1);
  });

  it("queues behind a turn at work", async () => {
    b.chat.snapshots["7"] = { chat: { ...idle, working: true, turn: "2" }, messages: earlier, cursor: "2" };
    await b.enter();
    await b.say("And then the tests.");
    expect(b.chat.sent).toMatchObject([{ action: "queue", turn: "2" }]);
    b.chat.update({ working: true, turn: "2", queued: ["10"] }, [reply("3", "2", "The turn before.")]);
    b.chat.update({ working: true, turn: "10" }, [reply("11", "10", "Tests next.")]);
    b.chat.update({}, [reply("12", "10", "Tests pass.")]);
    expect(b.spoken).toEqual(["Tests pass."]);
  });

  it("starts a chat that has no messages", async () => {
    b.chat.snapshots["7"] = { chat: { ...idle, resumable: false }, messages: [], cursor: "0" };
    await b.enter();
    await b.say("Hello.");
    expect(b.chat.sent).toMatchObject([{ action: "start" }]);
  });

  it("sends what was said in the order it was said", async () => {
    const first = hanging();
    b.chat.answers = [first.wait];
    await b.enter();
    await b.say("One.");
    await b.say("Two.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["One."]);
    first.answer("10");
    await b.settle();
    expect(b.chat.sent.map(p => p.text)).toEqual(["One.", "Two."]);
  });
});

describe("what isn't recorded", () => {
  it("is anything before the stream is open", async () => {
    b.desk.enter(b.page);
    b.desk.select("7");
    await b.settle();
    b.desk.press();
    await b.settle();
    b.hear();
    expect(b.state.talk).toBe("opening");
    b.desk.release();
    await b.connect();
    expect(b.state.notice).toContain("Nothing was recorded");
    expect(b.stream.sent).toEqual([]);
    expect(b.microphones).toBe(0);
  });

  it("is a discarded hold, whose transcript comes to nothing", async () => {
    await b.enter();
    await b.hold();
    b.desk.discard();
    expect(b.microphones).toBe(0);
    await b.written("Delete everything.");
    expect(b.stream.kinds()).toEqual(["input_audio", "discard_input"]);
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question).toBeUndefined();
    // The page lets go of a button that no longer holds anything.
    b.desk.release();
    expect(b.state.notice).toBe("Discarded. Nothing was sent.");
  });

  it("is a hold that the browser's question about the microphone ended", async () => {
    await b.enter();
    b.desk.press();
    b.desk.discard();
    await b.settle();
    expect(b.microphones).toBe(0);
    expect(b.state.notice).toContain("Nothing was recorded");
  });

  it("is silence", async () => {
    await b.enter();
    await b.say("  ");
    expect(b.chat.sent).toEqual([]);
    expect(b.state.notice).toContain("No words were heard");
  });

  it("is what was too long, though the button is still held", async () => {
    await b.enter();
    await b.hold();
    await b.isntWrittenDown("too_long");
    expect(b.microphones).toBe(0);
    b.desk.release();
    expect(b.state).toMatchObject({ talk: "off", transcribing: false });
    expect(b.state.notice).toContain("too long");
  });

  it("is anything while a question can only be answered on screen", async () => {
    b.chat.answers = [uncertain];
    await b.enter();
    await b.say("Only once.");
    b.desk.press();
    expect(b.microphones).toBe(0);
  });
});

describe("asking first", () => {
  it("holds a doubtful command until the user has read it", async () => {
    await b.enter();
    await b.say("Merge ticket 234.", merge);
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question).toMatchObject({ why: "doubts", text: "Merge ticket 234.", doubts: merge });
    b.desk.answer(b.state.question!.key, "Merge ticket 230.");
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 230." }]);
    expect(b.state.question).toBeUndefined();
  });

  it("sends nothing that is discarded, nor an empty text", async () => {
    await b.enter();
    await b.say("Merge ticket 234.", merge);
    const { key } = b.state.question!;
    b.desk.answer(key, "  ");
    expect(b.state.question).toBeDefined();
    b.desk.forget(key);
    b.desk.answer(key, "Merge ticket 234.");
    await b.settle();
    expect(b.state.question).toBeUndefined();
    expect(b.chat.sent).toEqual([]);
  });

  it("before a new session, once the old one can't go on", async () => {
    b.chat.snapshots["7"] = { chat: { ...idle, resumable: false }, messages: earlier, cursor: "2" };
    await b.enter();
    await b.say("Go on.");
    expect(b.state.question?.why).toBe("continue");
    expect(b.chat.sent).toEqual([]);
    b.desk.answer(b.state.question!.key, "Go on.");
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ action: "continue", text: "Go on." }]);
  });

  it("when the page has moved to another chat since", async () => {
    const other = { ...idle, id: "8", title: "Another", working: true, turn: "4" };
    b.chat.snapshots["8"] = { chat: other, messages: [], cursor: "4" };
    await b.enter("8");
    await b.hold();
    b.desk.release();
    b.desk.select("7");
    await b.settle();
    await b.written("For the other.");
    expect(b.state.question).toMatchObject({ why: "moved", chat: { id: "8", title: "Another" } });
    b.desk.answer(b.state.question!.key, "For the other.");
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ chat: "8", action: "queue", turn: "4" }]);
    expect(b.chat.followed).toEqual(["7"]);
  });

  // The question shows before its words are found.
  it("isn't aloud for a user who is answering already", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    void b.stream.receive({ kind: "transcript", utterance: 1, text: "Merge ticket 234", final: true, doubts: merge });
    for (let i = 0; i < 40 && !b.state.question; i++) await Promise.resolve(); // oxlint-disable-line no-await-in-loop -- one after another
    expect(b.state.question).toBeDefined();
    b.desk.press();
    await b.settle();
    b.desk.discard();
    await b.settle();
    expect(b.announced).toEqual([]);
  });
});

describe("a prompt that didn't get through", () => {
  it("is sent again unchanged while nobody knows", async () => {
    b.chat.answers = [uncertain, uncertain];
    await b.enter();
    await b.say("Only once.");
    b.desk.answer(b.state.question!.key, "Changed.");
    await b.settle();
    expect(b.state.question).toMatchObject({ why: "unknown", text: "Only once." });
    b.desk.answer(b.state.question!.key, "Only once.");
    await b.settle();
    expect(b.chat.sent).toHaveLength(3);
    expect(new Set(b.chat.sent.map(p => JSON.stringify(p))).size).toBe(1);
    expect(b.state.question).toBeUndefined();
  });

  it("needs nothing once the chat shows it, and its reply is read aloud", async () => {
    b.chat.answers = [uncertain];
    await b.enter();
    await b.say("Only once.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Only once.", b.chat.sent[0].requestId)]);
    expect(b.state.question).toBeUndefined();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
  });

  it("needs nothing when the chat shows it before the answer is lost", async () => {
    const answer = hanging();
    b.chat.answers = [answer.wait];
    await b.enter();
    await b.say("Only once.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Only once.", b.chat.sent[0].requestId)]);
    answer.fail(new VoiceChatError("unknown", "unreachable"));
    await b.settle();
    expect(b.state).toMatchObject({ sending: false, question: undefined });
  });

  it("looks again when a turn began meanwhile, and queues", async () => {
    await b.enter();
    b.chat.answers = [refuse("changed")];
    b.chat.snapshots["7"] = { chat: { ...idle, working: true, turn: "5" }, messages: [], cursor: "5" };
    await b.say("Next.");
    expect(b.chat.sent).toMatchObject([{ action: "start" }, { action: "queue", turn: "5" }]);
    expect(b.chat.sent[1].requestId).not.toBe(b.chat.sent[0].requestId);
    expect(b.state.question).toBeUndefined();
  });

  it("is asked about when it is refused, and can be corrected", async () => {
    b.chat.answers = [refuse("busy")];
    await b.enter();
    await b.say("Next.");
    expect(b.state.question).toMatchObject({ why: "refused", reason: "busy" });
    b.desk.answer(b.state.question!.key, "Next, please.");
    await b.settle();
    expect(b.chat.sent[1]).toMatchObject({ text: "Next, please." });
    expect(b.chat.sent[1].requestId).not.toBe(b.chat.sent[0].requestId);
  });
});

describe("what is read aloud", () => {
  it("is no history, and no reply to a prompt typed elsewhere", async () => {
    await b.enter();
    b.chat.update({ working: true, turn: "10" }, [said("10", "Typed.", "typed-elsewhere")]);
    b.chat.update({}, [reply("11", "10", "To the typed one.")]);
    await b.say("Go.");
    b.chat.give({ kind: "history", chat: idle, messages: [reply("12", "10", "Old.")], cursor: "12" });
    b.chat.update({});
    expect(b.spoken).toEqual([]);
    expect(b.state.messages.map(m => m.id)).toEqual(["12"]);
  });

  it("is a failed turn's reason too", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Working."), reply("12", "10", "The turn failed.", "system")]);
    expect(b.spoken).toEqual(["The turn failed."]);
  });

  it("isn't a reply that was missed, and the page says so", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.give({ kind: "status", status: "reconnecting" });
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.chat.give({ kind: "status", status: "live" });
    b.chat.update({});
    expect(b.spoken).toEqual([]);
    expect(b.state.notice).toContain("wasn’t read aloud");
  });

  it("is a last word that came live, though one on the way to it was missed", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.give({ kind: "status", status: "reconnecting" });
    b.chat.update({ working: true, turn: "10" }, [reply("11", "10", "Looking.")]);
    b.chat.give({ kind: "status", status: "live" });
    b.chat.update({}, [reply("12", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
  });

  it("waits for the user to finish talking", async () => {
    await b.enter();
    await b.say("Go.");
    await b.hold();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual([]);
    b.desk.release();
    expect(b.spoken).toEqual(["Done."]);
  });

  it.each<[string, () => unknown, string]>([
    ["what they say can't be written down", () => b.isntWrittenDown(), "Couldn’t write that down, so it wasn’t sent. Try again."],
    ["the microphone is taken away", () => b.losesMicrophone(), "The microphone"],
    ["they discard it", () => b.desk.discard(), "Discarded. Nothing was sent."],
  ])("waits no longer once %s", async (_, how, notice) => {
    await b.enter();
    await b.say("Go.");
    await b.hold();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual([]);
    await how();
    expect(b.spoken).toEqual(["Done."]);
    expect(b.state).toMatchObject({ talk: "off", unspoken: [] });
    expect(b.state.notice).toContain(notice);
    b.desk.release();
    expect(b.spoken).toEqual(["Done."]);
  });

  it.each([["talking again", () => b.desk.press()], ["Stop speaking", () => b.desk.stopSpeaking()]])("is silenced by %s, which stops no work", async (_, how) => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Done.")]);
    how();
    expect(b.state.speaking).toBe(false);
    expect(b.stream.kinds()).toContain("stop_playback");
    expect(b.speakers[0].log).toContain("stop playback-1");
  });

  it("says when it couldn't be", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Done.")]);
    await b.finishes("playback-1", "failed", "timeout");
    expect(b.state).toMatchObject({ speaking: false, notice: "Couldn’t read the reply aloud. It’s on screen." });
  });
});

describe("losing Slop Voice", () => {
  it("lets go of the microphone and says so, and the next press connects again", async () => {
    await b.enter();
    await b.hold();
    await b.loses();
    await b.settle();
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ voice: "lost", talk: "off" });
    expect(b.state.notice).toContain("lost before that was written down");
    expect(b.speakers[0].log.at(-1)).toBe("stop all");
    expect(b.transport.streams).toHaveLength(1);
    b.desk.press();
    expect(b.stream.reason).toBe("recovery");
    expect(b.speakers[0].log.at(-1)).toBe("unlock");
    await b.connect();
    b.hear();
    expect(b.state).toMatchObject({ voice: "open", talk: "listening", notice: undefined });
    b.desk.release();
    await b.written("Again.");
    expect(b.chat.sent).toMatchObject([{ text: "Again." }]);
  });

  it("leaves a reply on screen alone", async () => {
    await b.enter();
    await b.say("Go.");
    await b.loses();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.state.notice).toContain("It’s on screen");
    expect(b.state.messages.at(-1)?.text).toBe("Done.");
  });

  it("can't connect when Slop Voice has no room", async () => {
    await b.enter();
    await b.loses();
    b.desk.press();
    await b.loses("limit");
    await b.settle();
    expect(b.state).toMatchObject({ voice: "lost", talk: "off" });
    expect(b.state.notice).toContain("as much as it allows");
    expect(b.microphones).toBe(0);
  });
});

describe("the page", () => {
  it("connects by itself once voice is ready", async () => {
    vi.useFakeTimers();
    b.readiness = { status: "unreachable" };
    b.desk.enter(b.page);
    b.desk.select("7");
    await vi.advanceTimersByTimeAsync(0);
    expect(b.transport.streams).toHaveLength(0);
    b.readiness = { status: "ready", handsFree: true };
    await vi.advanceTimersByTimeAsync(10_000);
    expect(b.transport.streams).toHaveLength(1);
    vi.useRealTimers();
  });

  it("takes the microphone and the sound with it, but not what wasn't sent", async () => {
    await b.enter();
    await b.say("Merge ticket 234.", merge);
    b.desk.leave();
    expect(b.stream.signal.aborted).toBe(true);
    expect(b.speakers[0].log).toContain("close");
    expect(b.chat.followed).toEqual([]);
    await b.enter();
    expect(b.transport.streams).toHaveLength(2);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    await b.hold();
    b.desk.leave();
    expect(b.microphones).toBe(0);
  });

  it("follows a chat once, however often it is opened", async () => {
    b.desk.enter(b.page);
    b.desk.select("7");
    b.desk.leave();
    await b.enter();
    expect(b.chat.opened).toEqual(["7", "7"]);
    expect(b.chat.followed).toEqual(["7"]);
  });

  it("says why there is no chat, and tries again", async () => {
    b.chat.openFails = new VoiceChatError("unknown", "unreachable");
    await b.enter();
    expect(b.state.problem).toBe("unreachable");
    b.chat.openFails = undefined;
    b.desk.retry();
    await b.settle();
    expect(b.state).toMatchObject({ problem: undefined, chat: idle });
    b.chat.openFails = new VoiceChatError("refused", "missing");
    b.desk.select("9");
    await b.settle();
    expect(b.state.problem).toBe("missing");
  });
});

// The agent is at work on a turn, and an earlier reply is being read aloud.
async function readingWhileWorking() {
  await b.enter();
  await b.handsFree();
  await b.utters("Go.");
  b.chat.update({}, [reply("11", "10", "The first reply.")]);
  b.chat.update({ working: true, turn: "12", queued: ["14"] }, [said("12", "Typed.", "elsewhere")]);
  expect(b.state.speaking).toBe(true);
}

describe("hands-free", () => {
  const working = { working: true, turn: "10" };

  it("is entered only when asked, and takes turns without a button", async () => {
    await b.enter();
    expect(b.stream.mode).toBe("push_to_talk");
    expect(b.microphones).toBe(0);
    await b.handsFree();
    expect(b.stream.mode).toBe("hands_free");
    expect(b.speakers[0].log.at(-1)).toBe("unlock");
    expect(b.microphones).toBe(1);
    expect(b.state).toMatchObject({ talk: "listening", hands: { muted: false, hearing: false } });
    await b.starts();
    expect(b.state.hands?.hearing).toBe(true);
    await b.ends();
    expect(b.state).toMatchObject({ transcribing: true, hands: { hearing: false } });
    await b.written("Fix the last two.");
    expect(b.chat.sent).toMatchObject([{ text: "Fix the last two.", action: "start" }]);
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    expect(b.spoken).toEqual(["Fixed."]);
    expect(b.microphones).toBe(1);
  });

  it("isn't entered where turns can't be told, nor in the middle of a hold", async () => {
    await b.enter();
    await b.hold();
    b.desk.startHandsFree();
    expect(b.state.hands).toBeUndefined();
    b.desk.discard();
    b.readiness = { status: "ready", handsFree: false };
    b.desk.readiness.recheck();
    await b.settle();
    b.desk.startHandsFree();
    expect(b.state.hands).toBeUndefined();
    expect(b.microphones).toBe(0);
  });

  it("gives way to the user at once, and lets the agent work on", async () => {
    await readingWhileWorking();
    await b.starts("playback-1");
    expect(b.state.speaking).toBe(false);
    expect(b.stream.sent).toContainEqual(expect.objectContaining({ kind: "stop_playback", playbackId: "playback-1", over: { utterance: 2, silentInMs: 40 } }));
    await b.stream.receive({ kind: "speech_audio", playbackId: "playback-1", pcm: new Uint8Array(320) });
    expect(b.speakers[0].log.filter(entry => entry.startsWith("play "))).toEqual([]);
    b.chat.update({ working: true, turn: "12", queued: ["14"] }, [reply("13", "12", "Still at it.")]);
    expect(b.state.messages.at(-1)?.text).toBe("Still at it.");
    expect(b.state.chat).toMatchObject({ working: true, turn: "12", queued: ["14"] });
    expect(b.chat.cancelled).toEqual([]);
  });

  it("lets go of the microphone while muted, and drops the sentence it cut", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    b.desk.mute(true);
    expect(b.microphones).toBe(0);
    expect(b.stream.kinds().at(-1)).toBe("discard_input");
    expect(b.state.notice).toContain("Nothing of it was sent");
    await b.ends();
    await b.written("Half a sen");
    expect(b.chat.sent).toEqual([]);
    b.desk.mute(false);
    await b.settle();
    expect(b.microphones).toBe(1);
    expect(b.stream.mode).toBe("hands_free");
  });

  it("reads replies aloud while muted", async () => {
    await b.enter();
    await b.handsFree();
    await b.utters("Go.");
    b.desk.mute(true);
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
    expect(b.microphones).toBe(0);
  });

  it("ends with the microphone off and what was already said still sent", async () => {
    await readingWhileWorking();
    await b.starts();
    await b.ends();
    const { stream } = b;
    b.desk.endHandsFree();
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ hands: undefined, speaking: false, transcribing: true });
    expect(b.stream.mode).toBe("push_to_talk");
    expect(stream.signal.aborted).toBe(false);
    await stream.receive({ kind: "transcript", utterance: 2, text: "One more thing.", final: true, doubts: [] });
    await b.settle();
    expect(b.chat.sent.at(-1)).toMatchObject({ text: "One more thing.", action: "queue", turn: "12" });
    expect(stream.signal.aborted).toBe(true);
    expect(b.state.transcribing).toBe(false);
    expect(b.chat.cancelled).toEqual([]);
  });

  it("still takes down what was said when the page is left, and asks before sending it", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    await b.ends();
    const { stream } = b;
    b.desk.leave();
    expect(b.microphones).toBe(0);
    expect(stream.signal.aborted).toBe(false);
    await b.written("One more thing.");
    expect(stream.signal.aborted).toBe(true);
    expect(b.chat.sent).toEqual([]);
    await b.enter();
    expect(b.state.question).toMatchObject({ text: "One more thing.", chat: { id: "7" } });
  });

  it("ends when the page goes out of sight", async () => {
    await b.enter();
    await b.handsFree();
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    document.dispatchEvent(new Event("visibilitychange"));
    hidden.mockRestore();
    expect(b.microphones).toBe(0);
    expect(b.state.hands).toBeUndefined();
    expect(b.state.notice).toContain("out of sight");
  });

  it("ends when the connection is lost, and doesn't come back by itself", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    await b.loses();
    await b.settle();
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ hands: undefined, voice: "lost" });
    expect(b.state.notice).toContain("Say it again");
    expect(b.transport.streams).toHaveLength(2);
  });

  it("ends when nothing can be heard", async () => {
    await b.enter();
    await b.handsFree();
    await b.goesDeaf();
    expect(b.microphones).toBe(0);
    expect(b.state.hands).toBeUndefined();
    expect(b.state.notice).toContain("hold the button");
  });

  it("hears nothing once a question is heard, until it is settled", async () => {
    await b.enter();
    await b.handsFree();
    await b.utters("Merge ticket 234.", merge);
    expect(b.state.question).toBeDefined();
    b.desk.personalise({ sensitivity: "off" });
    b.sounds();
    expect(b.isHeard()).toBe(false);
    b.desk.forget(b.state.question!.key);
    await b.settle();
    expect(b.isHeard()).toBe(true);
  });

  it("tells Slop Voice how readily to be interrupted, then and later", async () => {
    await b.enter();
    b.desk.personalise({ sensitivity: "low" });
    await b.handsFree();
    b.desk.personalise({ sensitivity: "off" });
    expect(b.stream.sent.flatMap(m => m.kind === "set_sensitivity" ? [m.sensitivity] : [])).toEqual(["low", "off"]);
  });

  it.each(["Stop.", "Stop talking.", "Be quiet."])("takes %j for silence, and never for cancelling", async words => {
    await readingWhileWorking();
    await b.utters(words);
    expect(b.state.speaking).toBe(false);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.chat.sent).toHaveLength(1);
    expect(b.state.notice).toBe("The agent is still working. To stop that, say “cancel” or use Cancel turn.");
  });

  describe("cancelling a turn", () => {
    // Nothing has changed lately, unless the test says so.
    let now = 0;
    beforeEach(() => {
      now = 10_000;
      vi.spyOn(performance, "now").mockImplementation(() => now);
    });
    afterEach(() => { vi.restoreAllMocks(); });

    it("asks first when the turn began as they did, since another may have been meant", async () => {
      await readingWhileWorking();
      now += 5000;
      b.chat.update({ working: true, turn: "14" }, [reply("13", "12", "Done.")]);
      now += 600;
      await b.utters("Cancel the turn.");
      expect(b.chat.cancelled).toEqual([]);
      expect(b.state.doubtfulCancel).toMatchObject({ turn: "14", why: "just_began" });
      await b.desk.cancelTurn(b.state.doubtfulCancel!);
      expect(b.chat.cancelled).toEqual([{ chat: "7", turn: "14" }]);
    });

    it("happens for those words alone, on the turn that ran as they began", async () => {
      await readingWhileWorking();
      now += 5000;
      await b.starts();
      b.chat.update({ working: true, turn: "14" }, [reply("13", "12", "Done.")]);
      await b.ends();
      b.chat.cancels = () => Promise.resolve("not_running");
      await b.written("Cancel the turn.");
      expect(b.chat.cancelled).toEqual([{ chat: "7", turn: "12" }]);
      expect(b.state.notice).toContain("already ended");
      expect(b.chat.sent).toHaveLength(1);
    });

    it("says what else was dropped", async () => {
      await readingWhileWorking();
      await b.desk.cancelTurn({ chat: { id: "7", title: "Review component" }, turn: "12" });
      expect(b.state.notice).toBe("The turn was cancelled. What was waiting behind it (1) was dropped too.");
    });

    it("is asked about first when it may have been misheard", async () => {
      await readingWhileWorking();
      await b.utters("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
      expect(b.chat.cancelled).toEqual([]);
      expect(b.state.doubtfulCancel).toMatchObject({ turn: "12", why: "misheard" });
      expect(b.isHeard()).toBe(false);
      b.desk.keepTurn();
      await b.settle();
      expect(b.chat.cancelled).toEqual([]);
      expect(b.microphones).toBe(1);
    });

    it("does nothing with no turn running", async () => {
      await b.enter();
      await b.handsFree();
      await b.utters("Cancel the turn.");
      expect(b.chat.cancelled).toEqual([]);
      expect(b.chat.sent).toEqual([]);
      expect(b.state.notice).toContain("nothing was cancelled");
    });

    it("isn't claimed when the answer is lost", async () => {
      await b.enter();
      b.chat.update(working);
      b.chat.cancels = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
      now += 5000;
      await b.say("Stop the turn.");
      await b.settle();
      expect(b.chat.cancelled).toEqual([{ chat: "7", turn: "10" }]);
      expect(b.state).toMatchObject({ cancelling: false });
      expect(b.state.notice).toContain("Couldn’t confirm");
    });

    it("is asked of the agent once, however often the button is tapped", async () => {
      await b.enter();
      b.chat.update(working);
      let answer!: (outcome: "cancelled") => void;
      b.chat.cancels = () => new Promise(resolve => { answer = resolve; });
      const first = b.desk.cancelTurn({ chat: idle, turn: "10" });
      expect(b.state.cancelling).toBe(true);
      await b.desk.cancelTurn({ chat: idle, turn: "10" });
      expect(b.chat.cancelled).toHaveLength(1);
      answer("cancelled");
      await first;
      expect(b.state).toMatchObject({ cancelling: false, notice: "The turn was cancelled." });
    });
  });
});

async function commanded(words: string) {
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  b.chat.add({ id: "9", title: "Slop Factory review" });
  await b.say(words);
  return b.state.command!.key;
}

async function heldBack() {
  await b.handsFree();
  await b.utters("Then.", [{ words: "Then.", reason: "brief" }]);
  return b.state.held[0].key;
}

// A browser lets a page sound only from within the tap itself, so by the time
// anything has been awaited it is too late.
describe("a tap lets the page speak before it returns", () => {
  it.each<[string, () => Promise<() => void>]>([
    ["to talk", async () => () => b.desk.press()],
    ["to start hands-free", async () => () => b.desk.startHandsFree()],
    ["to read a message aloud", async () => () => b.desk.readAloud("2")],
    ["to hear a sample", async () => () => b.desk.sample()],
    ["to send what was held", async () => {
      const key = await heldBack();
      return () => b.desk.sendHeld(key);
    }],
    ["to say yes to a command", async () => {
      b.chat.creations = [uncertain];
      const key = await commanded("New chat.");
      return () => b.desk.acceptCommand(key);
    }],
    ["to choose a chat", async () => {
      const key = await commanded("Open the slop chat");
      return () => b.desk.pickChat(key, "9");
    }],
    ["to make a chat", async () => () => b.desk.createChat()],
  ])("%s", async (_, arrange) => {
    await b.enter();
    const tap = await arrange();
    const unlocks = () => b.speakers.flatMap(({ log }) => log).filter(entry => entry === "unlock").length;
    const before = unlocks();
    tap();
    expect(unlocks()).toBe(before + 1);
    await b.settle();
  });
});

describe("what the page may show", () => {
  it("knows that voice can't be used, though what Slop Voice offers never comes", async () => {
    b.transport.choices = () => b.transport.streams.length ? new Promise(() => {}) : Promise.resolve(b.choices);
    await b.enter();
    expect(b.state.readiness).toEqual({ status: "ready", handsFree: true });
    b.readiness = { status: "unreachable" };
    b.desk.readiness.recheck();
    await b.settle();
    expect(b.state.readiness).toEqual({ status: "unreachable" });
  });

  it("offers no hands-free while something is asked", async () => {
    await b.enter();
    expect(canStartHandsFree(b.state)).toBe(true);
    await b.say("Merge 234", merge);
    expect(canTalk(b.state)).toBe(true);
    expect(canStartHandsFree(b.state)).toBe(false);
    b.desk.startHandsFree();
    expect(b.state.hands).toBeUndefined();
  });

  it("has a question for the screen alone while muted", async () => {
    await b.enter();
    await b.handsFree();
    await b.utters("Merge 234", merge);
    expect(isForVoice(b.state)).toBe(true);
    b.desk.mute(true);
    expect(isForVoice(b.state)).toBe(false);
    b.desk.mute(false);
    expect(isForVoice(b.state)).toBe(true);
  });

  it("can undo a new name for as long as it speaks of it", async () => {
    await b.enter();
    await b.say("Call this chat Planning.");
    expect(canUndoName(b.state)).toBe(true);
    await b.say("Which chat is this?");
    expect(b.state.announcement).toMatch(/^This is Planning/);
    expect(canUndoName(b.state)).toBe(false);
  });
});
