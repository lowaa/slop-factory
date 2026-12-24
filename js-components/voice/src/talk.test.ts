import { beforeEach, describe, expect, it, vi } from "vitest";
import { MicrophoneError, type MicrophoneOptions } from "./microphone.ts";
import { Talk } from "./talk.ts";
import { VoiceSession } from "./session.ts";
import { TestPlayer, TestTransport } from "./test_transport.ts";
import type { Mode } from "./transport.ts";

const sound = (samples = 160, value = 7) => new Int16Array(samples).fill(value);
const settle = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); }; // oxlint-disable-line no-await-in-loop -- one microtask at a time

class Bench {
  readonly events: string[] = [];
  readonly levels: number[] = [];
  readonly transport = new TestTransport();
  readonly session: VoiceSession;
  readonly released = vi.fn();
  microphone!: MicrophoneOptions;
  allow!: () => void;
  deny!: (err: unknown) => void;
  readonly talk = new Talk({
    onState: state => this.events.push(state),
    onLevel: level => this.levels.push(level),
    onProblem: problem => this.events.push("problem " + problem),
    openMicrophone: options => {
      this.microphone = options;
      return new Promise((resolve, reject) => {
        this.allow = () => resolve({ release: this.released });
        this.deny = reject;
      });
    },
  });

  constructor(mode: Mode = "push_to_talk") {
    this.session = new VoiceSession({
      mode, transport: this.transport, player: new TestPlayer(),
      onTranscript: t => this.events.push("transcript " + t.text),
    });
  }

  async open() {
    const opened = this.session.start();
    await this.transport.streams[0].ready();
    await opened;
    return this.session;
  }

  // listening holds the button until something is heard.
  async listening() {
    this.talk.open(Promise.resolve(this.session));
    this.allow();
    await settle();
    this.microphone.onAudio(sound());
  }

  get sent() {
    return this.transport.streams[0].kinds();
  }
}

let b: Bench;
beforeEach(() => { b = new Bench(); });

describe("holding", () => {
  it("records from when sound arrives until it is let go", async () => {
    await b.open();
    b.talk.open(Promise.resolve(b.session));
    b.allow();
    await settle();
    expect(b.events).toEqual(["opening"]);
    b.microphone.onAudio(sound());
    expect(b.events).toEqual(["opening", "listening"]);
    expect(b.talk.finish()).toBe(1);
    expect(b.released).toHaveBeenCalledOnce();
    expect(b.events).toEqual(["opening", "listening", "off"]);
    b.microphone.onAudio(sound());
    expect(b.sent).toEqual(["input_audio", "end_of_input"]);
  });

  it("isn't listening while the stream is still opening", async () => {
    b.talk.open(b.open());
    b.allow();
    b.microphone.onAudio(sound());
    expect(b.talk.state).toBe("opening");
    await vi.waitFor(() => {
      b.microphone.onAudio(sound());
      expect(b.talk.state).toBe("listening");
    });
  });

  it("has no utterance when let go before anything was heard, and keeps no microphone", async () => {
    await b.open();
    b.talk.open(Promise.resolve(b.session));
    expect(b.talk.finish()).toBeUndefined();
    b.allow();
    await settle();
    expect(b.released).toHaveBeenCalledOnce();
    b.microphone.onAudio(sound());
    expect(b.sent).toEqual([]);
    expect(b.events).toEqual(["opening", "off"]);
  });

  it("takes nothing from an earlier hold's microphone", async () => {
    await b.open();
    b.talk.open(Promise.resolve(b.session));
    const { microphone, allow } = b;
    b.talk.finish();
    b.talk.open(Promise.resolve(b.session));
    allow();
    await settle();
    microphone.onAudio(sound());
    expect(b.talk.state).toBe("opening");
    expect(b.released).toHaveBeenCalledOnce();
  });

  it("shows how loud it is", async () => {
    await b.open();
    await b.listening();
    b.microphone.onAudio(sound(800, 0));
    b.microphone.onAudio(sound(640, 0));
    b.microphone.onAudio(sound(800, 0x7f_ff));
    expect(b.levels[0]).toBeLessThan(0.1);
    expect(b.levels.at(-1)).toBeCloseTo(1, 1);
    expect(b.levels).toHaveLength(3);
  });
});

describe("what ends a hold", () => {
  it("discards", async () => {
    await b.open();
    await b.listening();
    b.talk.discard();
    await b.transport.streams[0].receive({ kind: "transcript", utterance: 1, text: "too late", final: true, doubts: [] });
    expect(b.sent).toEqual(["input_audio", "discard_input"]);
    expect(b.released).toHaveBeenCalledOnce();
    expect(b.events).toEqual(["opening", "listening", "off"]);
  });

  it("is the microphone being taken away", async () => {
    await b.open();
    await b.listening();
    b.microphone.onLost!();
    expect(b.sent).toEqual(["input_audio", "discard_input"]);
    expect(b.events).toEqual(["opening", "listening", "off", "problem busy"]);
  });

  it("is the browser refusing the microphone", async () => {
    await b.open();
    b.talk.open(Promise.resolve(b.session));
    b.deny(new MicrophoneError("denied"));
    await settle();
    expect(b.events).toEqual(["opening", "off", "problem denied"]);
  });

  it("says nothing of a refusal after it was let go", async () => {
    b.talk.open(Promise.resolve(b.session));
    b.talk.discard();
    b.deny(new MicrophoneError("denied"));
    await settle();
    expect(b.events).toEqual(["opening", "off"]);
  });

  it("is muting a hands-free conversation, which can be opened again", async () => {
    b = new Bench("hands_free");
    await b.open();
    await b.listening();
    await b.transport.streams[0].receive({ kind: "speech_started", utterance: 1 });
    b.talk.discard();
    expect(b.released).toHaveBeenCalledOnce();
    b.microphone.onAudio(sound());
    expect(b.sent).toEqual(["input_audio", "discard_input"]);
    await b.listening();
    expect(b.sent.at(-1)).toBe("input_audio");
  });

  it("is a session that never opens", async () => {
    b.talk.open(Promise.reject(new Error("lost")));
    b.allow();
    await settle();
    expect(b.events).toEqual(["opening", "off"]);
    expect(b.released).toHaveBeenCalledOnce();
  });
});
