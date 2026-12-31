import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceSession } from "./session.ts";
import { RENEW_MS, TestPlayer, type TestStream, TestTransport } from "./test_transport.ts";
import { type Mode, StreamError } from "./transport.ts";

const sound = (samples = 160) => new Int16Array(samples).fill(7);
const speech = (playbackId: string, samples: number) => ({ kind: "speech_audio" as const, playbackId, pcm: new Uint8Array(samples * 2) });
const prepared = (playbackId: string) => ({ kind: "speech_prepared" as const, playbackId, speechClass: "failure" as const, fallback: "" });
const transcript = (utterance: number, text: string) => ({ kind: "transcript" as const, utterance, text, final: true, doubts: [] });
const started = (utterance: number) => ({ kind: "speech_started" as const, utterance });
const turnEnded = (utterance: number) => ({ kind: "turn_ended" as const, utterance, lastSpeechSample: undefined });
const discarded = (utterance: number) => ({ kind: "input_discarded" as const, utterance });
const ended = (playbackId: string, reason: "finished" | "stopped" | "interrupted" | "failed", failure = "") =>
  ({ kind: "playback_ended" as const, playbackId, reason, failure });

class Bench {
  readonly transport = new TestTransport();
  readonly player = new TestPlayer();
  readonly events: unknown[] = [];
  readonly session: VoiceSession;

  constructor(mode: Mode = "push_to_talk") {
    this.session = new VoiceSession({
    mode,
    transport: this.transport,
    player: this.player,
    onSpeechStarted: e => this.events.push(["started", e.utterance]),
    onTurnEnded: e => this.events.push(["turn ended", e.utterance]),
    onInputDiscarded: e => this.events.push(["discarded", e.utterance]),
    onTranscript: t => this.events.push(["transcript", t.utterance, t.text]),
    onInputFailed: f => this.events.push(["input failed", f.utterance, f.reason]),
    onSpeechPrepared: e => this.events.push(["prepared", e.playbackId, e.speechClass]),
    onPlaybackEnded: e => this.events.push(["playback", e.playbackId, e.reason, e.failure]),
    onRenewed: () => this.events.push(["renewed"]),
    onEnded: e => this.events.push(["ended", e.reason]),
    });
  }

  stream(n: number): TestStream {
    return this.transport.streams[n];
  }

  async open(renewAfterMs?: number) {
    const opened = this.session.start();
    await this.stream(0).ready(renewAfterMs);
    await opened;
    return this.stream(0);
  }

  // renewing opens the second stream, which is ready but not in use.
  async renewing() {
    vi.advanceTimersByTime(RENEW_MS);
    await this.stream(1).ready();
    return this.stream(1);
  }
}

// later is a promise that the test keeps, all that hangs on it included.
function later<T>() {
  let keep!: (value: T) => void;
  const promise = new Promise<T>(resolve => { keep = resolve; });
  return { promise, resolve: async (value: T) => { keep(value); await promise; } };
}

let b: Bench;
beforeEach(() => {
  vi.useFakeTimers();
  b = new Bench();
});
afterEach(() => { vi.useRealTimers(); });

describe("starting", () => {
  it("says why the stream is opened", async () => {
    void b.session.start("recovery");
    await b.stream(0).ready();
    expect(b.stream(0).reason).toBe("recovery");
  });

  it("starts once", () => {
    void b.session.start();
    expect(() => b.session.start()).toThrow("once");
  });

  it("throws when the server refuses, with no other event", async () => {
    const opened = b.session.start();
    const failed = expect(opened).rejects.toMatchObject({ failure: "refused" });
    await b.stream(0).receive(new StreamError("refused", "sign in"));
    await failed;
    expect(b.events).toEqual([]);
  });

  it("gives up on a server that never gets ready", async () => {
    const failed = expect(b.session.start()).rejects.toMatchObject({ failure: "lost" });
    vi.advanceTimersByTime(10_000);
    await failed;
    expect(b.stream(0).signal.aborted).toBe(true);
  });

  it("can be closed before the server is ready", async () => {
    const failed = expect(b.session.start()).rejects.toBeInstanceOf(StreamError);
    b.session.close();
    await failed;
    expect(b.stream(0).signal.aborted).toBe(true);
  });
});

describe("speaking to it", () => {
  it("numbers utterances and passes their transcripts on", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBe(1);
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBe(2);
    await s.receive(transcript(1, "one"), transcript(2, "two"));
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio", "end_of_input"]);
    expect(b.events).toEqual([["transcript", 1, "one"], ["transcript", 2, "two"]]);
  });

  it("ends an utterance only after the last of its audio", async () => {
    const s = await b.open();
    const last = later<Int16Array[]>();
    b.session.sendAudio(sound());
    expect(b.session.endInput(last.promise)).toBe(1);
    expect(s.kinds()).toEqual(["input_audio"]);
    await last.resolve([sound(), sound(0), sound()]);
    expect(s.kinds()).toEqual(["input_audio", "input_audio", "input_audio", "end_of_input"]);
  });

  it("ends an utterance without the last of its audio once the next begins", async () => {
    const s = await b.open();
    const last = later<Int16Array[]>();
    b.session.sendAudio(sound());
    b.session.endInput(last.promise);
    b.session.sendAudio(sound());
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio"]);
    const next = later<Int16Array[]>();
    expect(b.session.endInput(next.promise)).toBe(2);
    await last.resolve([sound()]);
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio"]);
    await next.resolve([]);
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio", "end_of_input"]);
  });

  it("sends nothing for an utterance with no audio", async () => {
    const s = await b.open();
    expect(b.session.endInput()).toBeUndefined();
    expect(s.sent).toEqual([]);
  });

  it("drops the rest of an utterance that has failed, and still ends it", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    await s.receive({ kind: "input_failed", utterance: 1, reason: "too_long" });
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBeUndefined();
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBe(2);
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio", "end_of_input"]);
  });

  it("waits for the server when it is two seconds behind, as after the page froze", async () => {
    const s = await b.open();
    for (let i = 0; i < 5; i++) b.session.sendAudio(sound(16_000));
    expect(b.session.endInput()).toBe(1);
    expect(s.kinds()).toEqual(["input_audio", "input_audio"]);
    await s.receive({ kind: "input_progress", receivedSamples: 16_000 });
    expect(s.kinds()).toEqual(["input_audio", "input_audio", "input_audio"]);
    await s.receive({ kind: "input_progress", receivedSamples: 48_000 });
    expect(s.kinds()).toEqual([...Array<string>(5).fill("input_audio"), "end_of_input"]);
    expect(b.events).toEqual([]);
  });

  it("sends more than is allowed at once in parts", async () => {
    const s = await b.open();
    b.session.sendAudio(sound(40_000));
    b.session.endInput();
    const sent = () => s.sent.map(m => m.kind === "input_audio" ? m.pcm.byteLength / 2 : m.kind);
    expect(sent()).toEqual([32_000]);
    await s.receive({ kind: "input_progress", receivedSamples: 32_000 });
    expect(sent()).toEqual([32_000, 8000, "end_of_input"]);
  });

  it("ends when the server falls too far behind", async () => {
    const s = await b.open();
    for (let i = 0; i < 12; i++) b.session.sendAudio(sound(16_000));
    expect(b.events).toEqual([]);
    b.session.sendAudio(sound(1));
    expect(b.events).toEqual([["input failed", 1, "disconnected"], ["ended", "failed"]]);
    expect(s.signal.aborted).toBe(true);
  });
});

describe("speech", () => {
  it("is finished once heard, not once sent", async () => {
    const s = await b.open();
    const id = b.session.speak("hello");
    await s.receive(speech(id, 100));
    b.player.onProgress(id, 100);
    await s.receive(speech(id, 50), ended(id, "finished"));
    expect(b.events).toEqual([]);
    b.player.onProgress(id, 150);
    expect(b.events).toEqual([["playback", id, "finished", ""]]);
    expect(s.sent.slice(1)).toEqual([100, 150].map(playedSamples => ({ kind: "playback_progress", playbackId: id, playedSamples, outputDelayMs: 40 })));
  });

  it("asks for a reply by default, and for what else it is told", async () => {
    const s = await b.open();
    const plain = b.session.speak("hello");
    const told = b.session.speak("hm", "amy", { source: "progress", options: { preset: "coach" } });
    expect(s.sent).toEqual([
      { kind: "speak", playbackId: plain, voice: "", source: "reply", text: "hello", options: {} },
      { kind: "speak", playbackId: told, voice: "amy", source: "progress", text: "hm", options: { preset: "coach" } },
    ]);
  });

  it("says what is coming, unless it was stopped", async () => {
    const s = await b.open();
    const [kept, stopped] = [b.session.speak("hello"), b.session.speak("hello")];
    b.session.stopPlayback(stopped);
    await s.receive(prepared(stopped), prepared(kept));
    expect(b.events.slice(1)).toEqual([["prepared", kept, "failure"]]);
  });

  it("is finished at once when there is nothing to hear", async () => {
    const s = await b.open();
    const id = b.session.speak("...");
    await s.receive(ended(id, "finished"));
    expect(b.events).toEqual([["playback", id, "finished", ""]]);
  });

  it("stops at once, and what was on its way isn't played", async () => {
    const s = await b.open();
    const id = b.session.speak("hello");
    await s.receive(speech(id, 100));
    b.session.stopPlayback(id);
    expect(b.events).toEqual([["playback", id, "stopped", ""]]);
    await s.receive(speech(id, 100), ended(id, "stopped"));
    expect(b.player.log).toEqual([`play ${id} 100`, `stop ${id}`]);
    expect(b.events).toHaveLength(1);
    expect(s.kinds()).toEqual(["speak", "stop_playback"]);
  });

  it.each(["interrupted", "failed"] as const)("is silenced when the server says it was %s", async reason => {
    const s = await b.open();
    const id = b.session.speak("hello");
    await s.receive(speech(id, 100), ended(id, reason, "x"));
    expect(b.player.log.at(-1)).toBe(`stop ${id}`);
    expect(b.events).toEqual([["playback", id, reason, "x"]]);
  });

  it("fails when there is no stream, after the caller has its id", async () => {
    const id = b.session.speak("hello");
    expect(b.events).toEqual([]);
    await Promise.resolve();
    expect(b.events).toEqual([["playback", id, "failed", "disconnected"]]);
  });
});

describe("the connection", () => {
  it("answers each heartbeat", async () => {
    const s = await b.open();
    await s.receive({ kind: "heartbeat" });
    expect(s.kinds()).toEqual(["heartbeat"]);
  });

  it("is lost after a silence, and not while the server is heard from", async () => {
    const s = await b.open(60_000);
    vi.advanceTimersByTime(19_999);
    await s.receive({ kind: "heartbeat" });
    vi.advanceTimersByTime(19_999);
    expect(b.events).toEqual([]);
    vi.advanceTimersByTime(1);
    expect(b.events).toEqual([["ended", "lost"]]);
    expect(s.signal.aborted).toBe(true);
  });

  it("reports everything under way before it ends", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    b.session.endInput();
    b.session.sendAudio(sound());
    const id = b.session.speak("hello");
    await s.receive(new StreamError("lost", "gone"));
    expect(b.events).toEqual([
      ["input failed", 2, "disconnected"],
      ["input failed", 1, "disconnected"],
      ["playback", id, "failed", "disconnected"],
      ["ended", "lost"],
    ]);
    expect(b.player.log).toContain(`stop ${id}`);
    b.session.sendAudio(sound());
    b.session.close();
    expect(b.events).toHaveLength(4);
  });

  it("is dropped by close, which silences the player", async () => {
    const s = await b.open();
    b.session.close();
    expect(s.signal.aborted).toBe(true);
    expect(b.player.log).toEqual(["stop all"]);
    expect(b.events).toEqual([["ended", "closed"]]);
  });
});

describe("renewing", () => {
  it("moves at once when nobody is speaking, and keeps counting", async () => {
    const first = await b.open();
    b.session.sendAudio(sound());
    b.session.endInput();
    await first.receive(transcript(1, "one"));
    const second = await b.renewing();
    expect(second.reason).toBe("renewal");
    expect(first.finished).toBe(true);
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBe(2);
    await second.receive(transcript(1, "two"));
    expect(b.events).toEqual([["transcript", 1, "one"], ["renewed"], ["transcript", 2, "two"]]);
  });

  it("waits for the last of an utterance's audio", async () => {
    const first = await b.open();
    const last = later<Int16Array[]>();
    b.session.sendAudio(sound());
    b.session.endInput(last.promise);
    const second = await b.renewing();
    expect(b.events).toEqual([]);
    await last.resolve([sound()]);
    expect(b.events).toEqual([["renewed"]]);
    expect(first.kinds()).toEqual(["input_audio", "input_audio", "end_of_input"]);
    expect(second.kinds()).toEqual([]);
  });

  it("gives a new stream nothing of an utterance that was lost with the old one", async () => {
    const first = await b.open();
    const last = later<Int16Array[]>();
    b.session.sendAudio(sound());
    b.session.endInput(last.promise);
    const second = await b.renewing();
    await first.receive(new StreamError("lost", "gone"));
    await last.resolve([sound()]);
    expect(b.events).toEqual([["renewed"], ["input failed", 1, "disconnected"]]);
    expect(second.kinds()).toEqual([]);
  });

  it("waits for the end of an utterance, and for its transcript on the old stream", async () => {
    const first = await b.open();
    b.session.sendAudio(sound());
    const second = await b.renewing();
    b.session.sendAudio(sound());
    expect(b.events).toEqual([]);
    b.session.endInput();
    expect(b.events).toEqual([["renewed"]]);
    expect(first.kinds()).toEqual(["input_audio", "input_audio", "end_of_input"]);
    expect(first.finished).toBe(false);
    b.session.sendAudio(sound());
    expect(second.kinds()).toEqual(["input_audio"]);
    await first.receive(transcript(1, "late"));
    expect(first.finished).toBe(true);
    expect(b.events.at(-1)).toEqual(["transcript", 1, "late"]);
  });

  it("waits for a playback to be heard", async () => {
    const first = await b.open();
    const id = b.session.speak("hello");
    await first.receive(speech(id, 100), ended(id, "finished"));
    await b.renewing();
    expect(first.finished).toBe(false);
    b.player.onProgress(id, 100);
    expect(first.finished).toBe(true);
    expect(b.events).toEqual([["playback", id, "finished", ""], ["renewed"]]);
  });

  it("tries again when the next stream fails, and the current one goes on", async () => {
    const first = await b.open();
    vi.advanceTimersByTime(RENEW_MS);
    await b.stream(1).receive(new StreamError("lost", "no"));
    await first.receive({ kind: "heartbeat" });
    expect(b.events).toEqual([]);
    vi.advanceTimersByTime(10_000);
    await b.stream(2).ready();
    expect(b.events).toEqual([["renewed"]]);
  });

  it("opens another when the server ends the stream for its age", async () => {
    const first = await b.open();
    await first.receive(new StreamError("limit", "old"));
    expect(b.stream(1).reason).toBe("renewal");
    await b.stream(1).ready();
    expect(b.events).toEqual([["renewed"]]);
  });

  it("takes the waiting stream over once when the current one ends mid-playback", async () => {
    const first = await b.open();
    const id = b.session.speak("hello");
    const second = await b.renewing();
    await first.receive(new StreamError("limit", "old"));
    expect(b.events).toEqual([["renewed"], ["playback", id, "failed", "disconnected"]].toReversed());
    expect(b.transport.streams).toHaveLength(2);
    b.session.sendAudio(sound());
    expect(second.kinds()).toEqual(["input_audio"]);
  });

  it("ends the session when no stream can replace one that has ended", async () => {
    const first = await b.open();
    await first.receive(new StreamError("limit", "old"));
    await b.stream(1).receive(new StreamError("lost", "gone"));
    expect(b.events).toEqual([["ended", "lost"]]);
  });
});

describe("discarding", () => {
  it("drops what is being said, and nothing before it", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    b.session.endInput();
    b.session.sendAudio(sound());
    b.session.discardInput();
    b.session.discardInput();
    expect(s.kinds()).toEqual(["input_audio", "end_of_input", "input_audio", "discard_input"]);
    await s.receive(transcript(1, "one"), discarded(2));
    b.session.sendAudio(sound());
    expect(b.session.endInput()).toBe(3);
    await s.receive(transcript(3, "three"));
    expect(b.events).toEqual([["transcript", 1, "one"], ["discarded", 2], ["transcript", 3, "three"]]);
  });

  it("wins over a turn that the server took for finished", async () => {
    b = new Bench("hands_free");
    const s = await b.open();
    b.session.sendAudio(sound());
    await s.receive(started(1));
    b.session.discardInput();
    await s.receive(turnEnded(1), transcript(1, "merge it"), discarded(0));
    expect(b.events).toEqual([["started", 1], ["discarded", 1]]);
  });

  it("drops the pieces of a dictation that have no transcript", async () => {
    b = new Bench("dictation");
    const s = await b.open();
    b.session.sendAudio(sound());
    await s.receive(started(1), transcript(1, "one"), started(2), started(3));
    b.session.discardInput();
    await s.receive(transcript(2, "two"), discarded(3));
    expect(b.events.slice(2)).toEqual([["started", 2], ["started", 3], ["discarded", 2], ["discarded", 3]]);
  });
});

describe("an open microphone", () => {
  beforeEach(() => { b = new Bench("hands_free"); });

  it("says how it is used on every stream", async () => {
    await b.open();
    await b.renewing();
    expect(b.transport.streams.map(s => s.mode)).toEqual(["hands_free", "hands_free"]);
  });

  it("leaves turns to the server", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    await s.receive(started(1), turnEnded(1), transcript(1, "one"), started(2));
    expect(b.session.endInput()).toBeUndefined();
    await s.receive(turnEnded(2), transcript(2, "two"));
    expect(b.session.endInput()).toBeUndefined();
    expect(s.kinds()).toEqual(["input_audio", "end_of_input"]);
    expect(b.events).toEqual([
      ["started", 1], ["turn ended", 1], ["transcript", 1, "one"], ["started", 2], ["turn ended", 2], ["transcript", 2, "two"],
    ]);
  });

  it("says when nothing can be heard", async () => {
    const s = await b.open();
    await s.receive({ kind: "input_failed", utterance: 0, reason: "unconfigured" });
    expect(b.events).toEqual([["input failed", 0, "unconfigured"]]);
  });

  it("moves between turns, and gives the next stream what the last may not have noticed", async () => {
    const first = await b.open();
    b.session.sendAudio(sound(100));
    await first.receive(started(1));
    const second = await b.renewing();
    expect(second.sent).toEqual([]);
    b.session.sendAudio(sound(20_000));
    await first.receive(turnEnded(1));
    expect(b.events).toEqual([["started", 1], ["turn ended", 1], ["renewed"]]);
    expect(first.kinds()).toEqual(["input_audio", "input_audio", "discard_input"]);
    expect(first.finished).toBe(false);
    // Of the turn's own audio only the pause that ended it.
    expect(second.sent.map(m => m.kind === "input_audio" && m.pcm.length / 2)).toEqual([3200]);
    // The old stream noticed the same speech before it was told to stop.
    await second.receive(started(1));
    await first.receive(started(2), transcript(2, "tw"), transcript(1, "one"));
    expect(first.finished).toBe(true);
    await second.receive(turnEnded(1), transcript(1, "two"));
    expect(b.events.slice(3)).toEqual([["started", 2], ["transcript", 1, "one"], ["turn ended", 2], ["transcript", 2, "two"]]);
  });

  it("takes a second of silence along when it moves in one", async () => {
    await b.open();
    for (let i = 0; i < 30; i++) b.session.sendAudio(sound(1000));
    // The server is behind in confirming, which a real one isn't.
    const second = await b.renewing();
    expect(second.sent.map(m => m.kind === "input_audio" && m.pcm.length / 2)).toEqual([16_000]);
  });

  it("reports the turn it was in when the connection goes", async () => {
    const s = await b.open();
    b.session.sendAudio(sound());
    await s.receive(started(1), new StreamError("lost", "gone"));
    expect(b.events).toEqual([["started", 1], ["input failed", 1, "disconnected"], ["ended", "lost"]]);
  });
});

describe("talking over a reply", () => {
  let s: TestStream;
  let first: string;
  let second: string;
  beforeEach(async () => {
    b = new Bench("hands_free");
    s = await b.open();
    b.session.sendAudio(sound());
    [first, second] = [b.session.speak("one"), b.session.speak("two")];
    await s.receive(speech(first, 100), speech(second, 100));
    b.player.heard = first;
    b.player.log.length = 0;
  });

  it("silences it before anything else, and plays none of it that comes late", async () => {
    await s.receive(started(1));
    expect(b.player.log).toEqual(["hold", `stop ${first}`]);
    expect(b.events).toEqual([["playback", first, "interrupted", ""], ["started", 1]]);
    expect(s.sent.at(-1)).toEqual({ kind: "stop_playback", playbackId: first, over: { utterance: 1, silentInMs: 40 } });
    await s.receive(speech(first, 100), ended(first, "interrupted"));
    expect(b.player.log).toHaveLength(2);
    expect(b.events).toHaveLength(2);
  });

  it("keeps what is behind it until the user has finished, new speech too", async () => {
    await s.receive(started(1));
    const third = b.session.speak("three");
    await s.receive(speech(second, 50), speech(third, 50));
    expect(b.player.log).not.toContain("resume");
    await s.receive(turnEnded(1));
    expect(b.player.log.slice(2)).toEqual([`play ${second} 50`, `play ${third} 50`, "resume"]);
    expect(s.kinds().filter(kind => kind === "stop_playback")).toHaveLength(1);
  });

  it.each([
    ["discarded", async () => { b.session.discardInput(); await s.receive(discarded(1)); }],
    ["failed", () => s.receive({ kind: "input_failed", utterance: 1, reason: "timeout" })],
  ])("goes on with the rest when what was said is %s", async (_, how) => {
    await s.receive(started(1));
    await how();
    expect(b.player.log.at(-1)).toBe("resume");
  });

  it("ends nothing when nothing was being heard", async () => {
    b.player.heard = undefined;
    await s.receive(started(1));
    expect(b.events).toEqual([["started", 1]]);
    expect(s.kinds()).not.toContain("stop_playback");
  });

  it("names the utterance as its own stream does", async () => {
    b = new Bench("hands_free");
    s = await b.open();
    b.session.sendAudio(sound());
    await s.receive(started(1), turnEnded(1), transcript(1, "one"));
    const next = await b.renewing();
    b.player.heard = b.session.speak("two");
    await next.receive(started(1));
    expect(b.events.at(-1)).toEqual(["started", 2]);
    expect(next.sent.at(-1)).toMatchObject({ over: { utterance: 1 } });
  });

  it("is as easy as the user has set, on the next stream too", async () => {
    b.session.setSensitivity("low");
    expect(s.sent.at(-1)).toEqual({ kind: "set_sensitivity", sensitivity: "low" });
    const next = await b.renewing();
    expect(next.sent).toEqual([{ kind: "set_sensitivity", sensitivity: "low" }]);
    b.session.setSensitivity("off");
    expect(s.sent.at(-1)).toEqual(next.sent.at(-1));
  });

  it("isn't for a microphone that is held", async () => {
    b = new Bench();
    s = await b.open();
    b.session.setSensitivity("low");
    expect(s.sent).toEqual([]);
  });
});

describe("how to listen", () => {
  it("is what the page last chose, on every stream", async () => {
    b = new Bench();
    b.session.setListening({ profile: "cloud", names: ["Aoife"], consents: ["transcription>ears.example"] });
    const first = await b.open();
    const chosen = { kind: "set_listening", profile: "cloud", names: ["Aoife"], consents: ["transcription>ears.example"] };
    expect(first.sent).toEqual([chosen]);
    b.session.sendAudio(sound());
    const next = await b.renewing();
    expect(next.sent).toEqual([chosen]);
    b.session.setListening({ names: [] });
    expect(first.sent.at(-1)).toEqual({ kind: "set_listening", names: [] });
    expect(next.sent.at(-1)).toEqual({ kind: "set_listening", names: [] });
  });

  it("goes with each speak too", async () => {
    b = new Bench();
    const s = await b.open();
    const own = { profile: "b", rate: 1.5, pronunciations: { nginx: "engine ex" }, consents: ["synthesis>x"], noMilestone: true };
    const playbackId = b.session.speak("hm", "amy", { source: "progress", ...own });
    expect(s.sent.at(-1)).toEqual({ kind: "speak", playbackId, voice: "amy", source: "progress", text: "hm", options: {}, ...own });
  });
});

describe("a dictation", () => {
  beforeEach(() => { b = new Bench("dictation"); });

  it("moves only once every piece has its transcript", async () => {
    const first = await b.open();
    b.session.sendAudio(sound());
    await first.receive(started(1), started(2));
    await b.renewing();
    await first.receive(transcript(2, "two"));
    expect(b.events).not.toContainEqual(["renewed"]);
    await first.receive(transcript(1, "one"));
    expect(b.events).toContainEqual(["renewed"]);
    expect(first.finished).toBe(true);
  });

  it("ends when the server says so, on the stream it was ended on", async () => {
    const first = await b.open();
    b.session.sendAudio(sound());
    b.session.endInput();
    await b.renewing();
    expect(first.finished).toBe(false);
    await first.receive(turnEnded(0));
    expect(first.finished).toBe(true);
    expect(b.events).toEqual([["turn ended", 0], ["renewed"]]);
  });
});

const lastSound = (utterance: number, lastSpeechSample: number) => ({ kind: "turn_ended" as const, utterance, lastSpeechSample });
const setup = async (mode: Mode = "push_to_talk", takesTimings = true) => {
  const transport = new TestTransport();
  const player = new TestPlayer();
  const spokenAt: (number | undefined)[] = [];
  const audible: unknown[] = [];
  const session = new VoiceSession({
    mode, transport, player, onTranscript: t => spokenAt.push(t.spokenAt),
    onAudible: e => audible.push([e.playbackId, e.at, e.waited]),
  });
  const opened = session.start();
  transport.streams[0].takesTimings = takesTimings;
  await transport.streams[0].ready();
  await opened;
  const reports = () => transport.streams.flatMap(({ sent }) => sent.filter(m => m.kind === "playback_audible" || m.kind === "turn_report"));
  return { transport, player, session, stream: transport.streams[0], spokenAt, audible, reports };
};

describe("timings", () => {
  it("know when the last sound was, however late the server says so", async () => {
    const { session, stream, spokenAt } = await setup();
    const began = performance.now();
    vi.advanceTimersByTime(1000);
    session.sendAudio(sound(16_000)); // heard since it began
    vi.advanceTimersByTime(500);
    session.sendAudio(sound(8000));
    session.endInput();
    vi.advanceTimersByTime(300);
    await stream.receive(lastSound(1, 4000), transcript(1, "one"));
    session.sendAudio(sound(1600));
    session.endInput();
    await stream.receive(turnEnded(2), transcript(2, "two"));
    session.sendAudio(sound(1600));
    session.endInput();
    // The stream's samples, not the utterance's.
    await stream.receive(lastSound(3, 24_000 + 1600 + 800), transcript(3, "three"));
    expect(spokenAt).toEqual([began + 250, undefined, performance.now() - 50]);
  });

  it("know it on a new stream, whose samples are counted anew", async () => {
    const { session, transport, stream, spokenAt } = await setup("hands_free");
    session.sendAudio(sound(32_000));
    await stream.receive(started(1), lastSound(1, 100)); // whose transcript is yet to come
    vi.advanceTimersByTime(RENEW_MS);
    await transport.streams[1].ready();
    await transport.streams[1].receive(started(1), lastSound(1, 1600));
    await stream.receive(started(2), lastSound(2, 100)); // it had begun to hear the same
    await transport.streams[1].receive(transcript(1, "two"));
    // It was given the last fifth of a second at once.
    expect(spokenAt).toEqual([performance.now() - 100]);
  });

  it("tell when a playback is heard, once, by the page's own clock", async () => {
    const { session, player, audible, reports } = await setup();
    const id = session.speak("Hello.");
    vi.advanceTimersByTime(900);
    player.onAudible(id, 100);
    expect(audible).toEqual([[id, performance.now() - 100, undefined]]);
    expect(reports()).toEqual([{ kind: "playback_audible", playbackId: id, afterMs: 800 }]);
  });

  it("don't time what had to wait for other speech or for the user", async () => {
    const { session, player, stream, audible, reports } = await setup("hands_free");
    const [first, second] = [session.speak("One."), session.speak("Two.")];
    player.hold = () => { player.onAudible(first, 0); return first; }; // it was being heard
    await stream.receive(started(1));
    const third = session.speak("Three.");
    player.onAudible(second, 0);
    player.onAudible(third, 0);
    expect(audible.map(e => (e as unknown[])[2])).toEqual([undefined, "user", "user"]);
    expect(reports()).toHaveLength(1);
    const fourth = session.speak("Four.");
    await stream.receive(turnEnded(1), transcript(1, "x"));
    const fifth = session.speak("Five.");
    player.onAudible(fourth, 0);
    player.onAudible(fifth, 0);
    expect(audible.slice(3).map(e => (e as unknown[])[2])).toEqual(["user", "speech"]);
    expect(reports()).toHaveLength(1);
  });

  it("go only to a server that takes them", async () => {
    const report = { input: "push_to_talk", outcome: "spoken", agentWaitMs: 5 } as const;
    const old = await setup("push_to_talk", false);
    expect(old.session.reportTurn(report)).toBe(false);
    old.player.onAudible(old.session.speak("Hello."), 0);
    expect(old.audible).toHaveLength(1);
    expect(old.reports()).toEqual([]);
    const now = await setup();
    expect(now.session.reportTurn(report)).toBe(true);
    expect(now.reports()).toEqual([{ kind: "turn_report", ...report }]);
    now.session.close();
    expect(now.session.reportTurn(report)).toBe(false);
  });
});
