import { ReadinessWatch, type MicrophoneOptions, type Readiness } from "@slop-factory/voice";
import { TestPlayer, TestTransport } from "@slop-factory/voice/testing";
import type { ChatState, FollowEvent, Prompt, Snapshot, VoiceChat, VoiceMessage } from "../voice/voice_chat";
import { VoiceDesk } from "../voice/voice_desk";

export const idle: ChatState = {
  id: "7", title: "Review component", scope: { kind: "ticket", target: "7" }, archived: false, working: false,
  canSteer: false, queued: [], resumable: true, workspaceUnavailable: false,
};

export const said = (id: string, text: string, requestId?: string): VoiceMessage =>
  ({ id, role: "user", text, sentAt: "2026-01-01T12:00:00Z", requestId, turn: id });
export const reply = (id: string, turn: string, text: string, role = "assistant"): VoiceMessage =>
  ({ id, role, text, sentAt: "2026-01-01T12:00:00Z", turn });

export const earlier = [said("1", "How is the review going?"), reply("2", "1", "Two findings are left.")];

// The test answers for the daemon.
export class TestChat implements VoiceChat {
  readonly sent: Prompt[] = [];
  readonly opened: string[] = [];
  readonly followed: string[] = [];
  snapshots: Record<string, Snapshot> = { 7: { chat: idle, messages: earlier, cursor: "2" } };
  recent: ChatState[] = [idle];
  // Each prompt's answer. The message's ID counts up from 10 otherwise.
  answers: (() => Promise<{ message: string }>)[] = [];
  openFails?: Error;
  private listen?: (event: FollowEvent) => void;

  list() {
    return Promise.resolve({ chats: this.recent });
  }

  open(chat: string) {
    this.opened.push(chat);
    return this.openFails ? Promise.reject(this.openFails) : Promise.resolve(this.snapshots[chat]);
  }

  send(prompt: Prompt) {
    this.sent.push(prompt);
    return this.answers.shift()?.() ?? Promise.resolve({ message: String(9 + this.sent.length) });
  }

  follow(chat: string, _cursor: string, listen: (event: FollowEvent) => void) {
    this.followed.push(chat);
    this.listen = listen;
    return () => {
      this.followed.splice(this.followed.indexOf(chat), 1);
      if (this.listen === listen) this.listen = undefined;
    };
  }

  // Every request to stop the agent's work.
  readonly cancelled: { chat: string; turn: string }[] = [];
  cancels: () => Promise<"cancelled" | "not_running"> = () => Promise.resolve("cancelled");

  cancel(chat: string, turn: string) {
    this.cancelled.push({ chat, turn });
    return this.cancels();
  }

  give(event: FollowEvent) {
    this.listen?.(event);
  }

  update(change: Partial<ChatState>, messages: VoiceMessage[] = []) {
    this.give({ kind: "update", chat: { ...idle, ...change }, messages, cursor: messages.at(-1)?.id ?? "2" });
  }
}

export class TestSpeaker extends TestPlayer {
  unlock() {
    this.log.push("unlock");
    return Promise.resolve();
  }

  close() {
    this.log.push("close");
    return Promise.resolve();
  }
}

const settle = async () => { for (let i = 0; i < 40; i++) await Promise.resolve(); }; // oxlint-disable-line no-await-in-loop -- one microtask at a time

// VoiceBench is a desk whose daemon, Slop Voice and microphone are the test.
export class VoiceBench {
  readonly chat = new TestChat();
  readonly transport = new TestTransport();
  readonly speakers: TestSpeaker[] = [];
  readiness: Readiness = { status: "ready", handsFree: true };
  microphones = 0;
  private microphone?: MicrophoneOptions;
  readonly desk: VoiceDesk;
  private said = 0;

  constructor() {
    this.transport.readiness = () => Promise.resolve(this.readiness);
    this.desk = new VoiceDesk({
      chat: this.chat, transport: this.transport, readiness: new ReadinessWatch(this.transport),
      speaker: () => {
        const speaker = new TestSpeaker();
        this.speakers.push(speaker);
        return speaker;
      },
      openMicrophone: options => {
        this.microphone = options;
        this.microphones++;
        return Promise.resolve({ release: () => { this.microphones--; } });
      },
    });
  }

  settle = settle;

  get state() {
    return this.desk.state.snapshot();
  }

  get stream() {
    return this.transport.streams.at(-1)!;
  }

  // The page is shown on a chat, connected to Slop Voice.
  async enter(chat = "7") {
    this.desk.enter();
    this.desk.select(chat);
    await settle();
    this.chat.give({ kind: "status", status: "live" });
    await this.connect();
  }

  async connect() {
    this.said = 0;
    await this.stream.ready();
    await settle();
  }

  hear(level = 3000) {
    this.microphone!.onAudio(new Int16Array(800).fill(level));
  }

  async hold() {
    this.desk.press();
    await settle();
    this.hear();
  }

  // A hands-free conversation, with the microphone on.
  async handsFree() {
    this.desk.startHandsFree();
    await this.connect();
    this.hear();
  }

  // The user begins to talk, over what is being heard if anything.
  async starts(over?: string) {
    this.speakers.at(-1)!.heard = over;
    await this.stream.receive({ kind: "speech_started", utterance: this.said + 1 });
    this.speakers.at(-1)!.heard = undefined;
  }

  ends() {
    return this.stream.receive({ kind: "turn_ended", utterance: this.said + 1, lastSpeechSample: undefined });
  }

  // Something said hands-free, and written down as text.
  async utters(text: string, doubts: { words: string; reason: "unclear" | "corrected" | "critical" }[] = []) {
    await this.starts();
    await this.ends();
    await this.written(text, doubts);
  }

  // Something said, and written down as text.
  async say(text: string, doubts: { words: string; reason: "unclear" | "corrected" | "critical" }[] = []) {
    await this.hold();
    this.desk.release();
    await this.written(text, doubts);
  }

  async written(text: string, doubts: { words: string; reason: "unclear" | "corrected" | "critical" }[] = []) {
    await this.stream.receive({ kind: "transcript", utterance: ++this.said, text, final: true, doubts });
    await settle();
  }

  // What has been asked to be read aloud, on this stream.
  get spoken() {
    return this.stream.sent.flatMap(m => m.kind === "speak" ? [m.text] : []);
  }
}
