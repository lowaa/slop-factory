import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceSession } from "./session.ts";
import { RENEW_MS, TestPlayer, type TestStream, TestTransport } from "./test_transport.ts";
import { StreamError } from "./transport.ts";

const sound = (samples = 160) => new Int16Array(samples).fill(7);
const speech = (playbackId: string, samples: number) => ({ kind: "speech_audio" as const, playbackId, pcm: new Uint8Array(samples * 2) });
const transcript = (utterance: number, text: string) => ({ kind: "transcript" as const, utterance, text, final: true });
const ended = (playbackId: string, reason: "finished" | "stopped" | "interrupted" | "failed", failure = "") =>
  ({ kind: "playback_ended" as const, playbackId, reason, failure });

class Bench {
  readonly transport = new TestTransport();
  readonly player = new TestPlayer();
  readonly events: unknown[] = [];
  readonly session = new VoiceSession({
    transport: this.transport,
    player: this.player,
    onTranscript: t => this.events.push(["transcript", t.utterance, t.text]),
    onInputFailed: f => this.events.push(["input failed", f.utterance, f.reason]),
    onSpeechPrepared: e => this.events.push(["prepared", e.playbackId, e.speechClass]),
    onPlaybackEnded: e => this.events.push(["playback", e.playbackId, e.reason, e.failure]),
    onRenewed: () => this.events.push(["renewed"]),
    onEnded: e => this.events.push(["ended", e.reason]),
  });

  stream(n: number): TestStream {
    return this.transport.streams[n];
  }

  async open(renewAfterMs?: number) {
    const started = this.session.start();
    await this.stream(0).ready(renewAfterMs);
    await started;
    return this.stream(0);
  }

  // renewing opens the second stream, which is ready but not in use.
  async renewing() {
    vi.advanceTimersByTime(RENEW_MS);
    await this.stream(1).ready();
    return this.stream(1);
  }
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
    const started = b.session.start();
    const failed = expect(started).rejects.toMatchObject({ failure: "refused" });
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

  it("ends when the server falls more than two seconds behind", async () => {
    const s = await b.open();
    b.session.sendAudio(sound(32_000));
    expect(b.events).toEqual([]);
    await s.receive({ kind: "input_progress", receivedSamples: 16_000 });
    b.session.sendAudio(sound(16_000));
    expect(b.events).toEqual([]);
    b.session.sendAudio(sound(1));
    expect(b.events).toEqual([["input failed", 1, "disconnected"], ["ended", "failed"]]);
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
    expect(s.sent.slice(1)).toEqual([100, 150].map(playedSamples => ({ kind: "playback_progress", playbackId: id, playedSamples })));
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
    const prepared = (playbackId: string) => ({ kind: "speech_prepared" as const, playbackId, speechClass: "failure" as const, fallback: "" });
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
