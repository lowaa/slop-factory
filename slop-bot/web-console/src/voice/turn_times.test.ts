import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { StreamError } from "@slop-factory/voice";
import { idle, reply, VoiceBench } from "../test/voice";
import { TURN_EVENT, type TurnTiming } from "./turn_times";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
let told: TurnTiming[];
const tell = ({ detail }: CustomEvent<TurnTiming>) => { told.push(detail); };
beforeEach(() => {
  vi.useFakeTimers();
  told = [];
  globalThis.addEventListener(TURN_EVENT, tell);
  b = new VoiceBench();
});
afterEach(() => {
  b.desk.leave();
  globalThis.removeEventListener(TURN_EVENT, tell);
  vi.useRealTimers();
});

const pass = (ms: number) => vi.advanceTimersByTime(ms);
const doubts = [{ words: "234", reason: "critical" as const }];

// Words whose last sound was the end of what was recorded, written down in 700 ms.
async function ask(text: string, doubted: typeof doubts = []) {
  await b.hold(); // 800 samples
  b.desk.release();
  pass(700);
  await b.stream.receive({ kind: "turn_ended", utterance: 1, lastSpeechSample: 800 - 1 });
  await b.written(text, doubted);
}

const answer = (id = "11", turn = "10") => b.chat.update({}, [reply(id, turn, "Done.")]);

describe("a turn's times", () => {
  it("run from the last sound to the prompt, the reply and its first sound", async () => {
    await b.enter();
    await ask("Fix it.");
    pass(8000);
    answer();
    pass(1300);
    b.sounds(100);
    expect(b.reported).toEqual([{
      kind: "turn_report", input: "push_to_talk", outcome: "spoken",
      speechToPromptMs: expect.closeTo(700, 0), agentWaitMs: 8000, replyToAudioMs: 1200,
    }]);
    expect(told).toEqual([{
      input: "push_to_talk", outcome: "spoken", outputLatencyMs: 40, overheadMs: expect.closeTo(1900, 0),
      speechToPromptMs: expect.closeTo(700, 0), agentWaitMs: 8000, replyToAudioMs: 1200,
    }]);
    // Reading it again is no turn.
    b.desk.readAloud("11");
    b.sounds();
    expect(told).toHaveLength(1);
  });

  it("are those of hands-free too, and unknown if the server can't tell", async () => {
    await b.enter();
    await b.handsFree();
    await b.utters("Fix it.");
    answer();
    b.sounds();
    expect(b.reported).toMatchObject([{ input: "hands_free", outcome: "spoken", agentWaitMs: 0, replyToAudioMs: 0 }]);
    expect(b.reported[0].speechToPromptMs).toBeUndefined();
    expect(told[0].overheadMs).toBeUndefined();
  });

  it("aren't those of what is typed", async () => {
    await b.enter();
    b.desk.type("Fix it.");
    b.desk.sendTyped();
    await b.settle();
    answer();
    b.sounds();
    expect(told).toEqual([]);
  });
});

const outcome = () => told.map(t => [t.outcome, t.overheadMs]);

describe("a turn that was held up", () => {
  it("by a question", async () => {
    await b.enter();
    await ask("Merge ticket 234.", doubts);
    b.desk.answer(b.state.question!.key, "Merge ticket 234.");
    await b.settle();
    answer();
    b.sounds();
    expect(outcome()).toEqual([["awaited_user", undefined]]);
  });

  it("by a question about what was said before it", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    await b.ends();
    await b.stream.receive({ kind: "speech_started", utterance: 2 });
    await b.written("Merge ticket 234.", doubts);
    await b.ends();
    await b.written("Then this.");
    b.desk.forget(b.state.question!.key);
    await b.settle();
    expect(b.chat.sent.map(p => p.text)).toEqual(["Then this."]);
    answer();
    b.sounds();
    expect(outcome()).toEqual([["awaited_user", undefined]]);
  });

  it("but not by a doubt whether it arrived, which has its prompt's own time", async () => {
    b.chat.answers = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))];
    await b.enter();
    await ask("Fix it.");
    pass(5000);
    b.desk.answer(b.state.question!.key, "Fix it.");
    await b.settle();
    answer("12", "11");
    b.sounds();
    expect(told).toMatchObject([{ outcome: "spoken", speechToPromptMs: expect.closeTo(700, 0), agentWaitMs: 5000 }]);
  });

  it("by the user talking when the reply came", async () => {
    await b.enter();
    await ask("Fix it.");
    await b.hold();
    answer();
    b.desk.discard();
    b.sounds();
    expect(outcome()).toEqual([["awaited_user", undefined]]);
  });

  it("by other speech", async () => {
    await b.enter();
    await ask("Fix it.");
    b.desk.sample();
    answer();
    b.sounds();
    expect(outcome()).toEqual([["awaited_speech", undefined]]);
  });
});

describe("a reply that isn't heard", () => {
  const cases: [string, () => Promise<void> | void][] = [
    ["as it is quiet hours", () => { b.desk.personalise({ quietHours: "00:00-23:59" }); answer(); }],
    ["as it can't be said", async () => {
      answer();
      await b.stream.receive({ kind: "playback_ended", playbackId: "playback-1", reason: "failed", failure: "timeout" });
    }],
    ["as the user stopped it", () => { answer(); b.desk.stopSpeaking(); }],
    ["as the user talked, and then stopped it all", async () => { await b.hold(); answer(); b.desk.stopSpeaking(); }],
    ["as the page moved on", () => { b.desk.select(undefined); }],
    ["as it came while disconnected", () => {
      b.chat.give({ kind: "status", status: "reconnecting" });
      answer();
      b.chat.give({ kind: "status", status: "live" });
    }],
  ];

  it.each(cases)("%s", async (_, happens) => {
    await b.enter();
    await ask("Fix it.");
    await happens();
    expect(told.map(t => t.outcome)).toEqual(["not_spoken"]);
    expect(b.reported).toHaveLength(1);
  });

  it("is told of once voice is back", async () => {
    await b.enter();
    await ask("Fix it.");
    answer();
    await b.stream.receive(new StreamError("lost", ""));
    expect(told.map(t => t.outcome)).toEqual(["not_spoken"]);
    expect(b.reported).toEqual([]);
    await b.settle();
    pass(60_000);
    await b.settle();
    await b.connect();
    expect(b.reported).toMatchObject([{ outcome: "not_spoken" }]);
  });

  it("is one of another chat", async () => {
    b.chat.snapshots["8"] = { chat: { ...idle, id: "8" }, messages: [], cursor: "0" };
    let sent!: () => void;
    b.chat.answers = [() => new Promise(resolve => { sent = () => { resolve({ message: "10" }); }; })];
    await b.enter();
    await ask("Fix it.");
    b.desk.select("8");
    sent();
    await b.settle();
    expect(told.map(t => t.outcome)).toEqual(["not_spoken"]);
  });
});

it("tells nothing of what was said", async () => {
  await b.enter();
  await ask("MARKER words.");
  b.chat.update({}, [reply("11", "10", "MARKER reply.")]);
  b.sounds();
  const names = new Set(["agentWaitMs", "input", "kind", "outcome", "overheadMs", "outputLatencyMs", "replyToAudioMs", "speechToPromptMs"]);
  expect(b.reported).toHaveLength(1);
  for (const report of [...b.reported, ...told]) {
    expect(Object.keys(report).filter(name => !names.has(name))).toEqual([]);
    expect(JSON.stringify(report)).not.toContain("MARKER");
  }
});
