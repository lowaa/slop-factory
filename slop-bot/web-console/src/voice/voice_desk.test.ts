import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { StreamError } from "@slop-factory/voice";
import { earlier, idle, reply, said, VoiceBench } from "../test/voice";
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
    await b.stream.receive({ kind: "input_failed", utterance: 1, reason: "too_long" });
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
    await b.stream.receive({ kind: "playback_ended", playbackId: "playback-1", reason: "failed", failure: "timeout" });
    expect(b.state).toMatchObject({ speaking: false, notice: "Couldn’t read the reply aloud. It’s on screen." });
  });
});

describe("losing Slop Voice", () => {
  it("lets go of the microphone and says so, and the next press connects again", async () => {
    await b.enter();
    await b.hold();
    await b.stream.receive(new StreamError("lost", "gone"));
    await b.settle();
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ voice: "lost", talk: "off" });
    expect(b.state.notice).toContain("lost before that was written down");
    expect(b.speakers[0].log).toContain("close");
    expect(b.transport.streams).toHaveLength(1);
    b.desk.press();
    expect(b.stream.reason).toBe("recovery");
    expect(b.speakers[1].log).toEqual(["unlock"]);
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
    await b.stream.receive(new StreamError("lost", "gone"));
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.state.notice).toContain("It’s on screen");
    expect(b.state.messages.at(-1)?.text).toBe("Done.");
  });

  it("can't connect when Slop Voice has no room", async () => {
    await b.enter();
    await b.stream.receive(new StreamError("lost", "gone"));
    b.desk.press();
    await b.stream.receive(new StreamError("limit", "full"));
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
    b.readiness = { status: "ready" };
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
