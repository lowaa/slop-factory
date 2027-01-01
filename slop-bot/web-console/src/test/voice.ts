import { MemoryStore, type KeyValueStore } from "@slop-factory/storage";
import { MicrophoneError, ReadinessWatch, StreamError, type Choices, type Doubt, type MicrophoneOptions, type MicrophoneProblem, type Readiness } from "@slop-factory/voice";
import { TestPlayer, TestTransport } from "@slop-factory/voice/testing";

import type { Desk } from "../voice/desk";
import { SettingsStore } from "../voice/settings_store";
import type { CheckParts } from "../voice/setup_check/setup_check";
import type { ChatQuery, ChatState, FollowEvent, NewChat, Prompt, Snapshot, VoiceChat, VoiceMessage } from "../voice/voice_chat";
import { VoiceDesk } from "../voice/voice_desk";

export const idle: ChatState = {
  id: "7", title: "Review component", unnamed: false, created: "2026-01-01T09:30:00Z", scope: { kind: "ticket", target: "7" }, archived: false, working: false,
  canSteer: false, queued: [], resumable: true, workspaceUnavailable: false,
  activity: "2026-01-01T12:00:00Z", settings: { harness: "example", model: "", effort: "", mode: "management" },
};

export const said = (id: string, text: string, requestId?: string): VoiceMessage =>
  ({ id, role: "user", text, sentAt: "2026-01-01T12:00:00Z", requestId, turn: id });
export const reply = (id: string, turn: string, text: string, role = "assistant"): VoiceMessage =>
  ({ id, role, text, sentAt: "2026-01-01T12:00:00Z", turn });

export const earlier = [said("1", "How is the review going?"), reply("2", "1", "Two findings are left.")];

// The test answers for the daemon.
class TestChat implements VoiceChat {
  readonly sent: Prompt[] = [];
  readonly opened: string[] = [];
  snapshots: Record<string, Snapshot> = { 7: { chat: idle, messages: earlier, cursor: "2" } };
  recent: ChatState[] = [idle];
  // Each prompt's answer. The message's ID counts up from 10 otherwise.
  answers: (() => Promise<{ message: string }>)[] = [];
  openFails?: Error;
  readonly listed: ChatQuery[] = [];
  readonly created: NewChat[] = [];
  // Each creation's answer. The chat's ID counts up from 20 otherwise.
  creations: (() => Promise<ChatState>)[] = [];
  // Who follows which chat, from where.
  readonly listeners: { chat: string; cursor: string; listen: (event: FollowEvent) => void }[] = [];

  // Whether a chat belongs in a list is the daemon's rule: a test says which
  // chats a scope has.
  scoped: Record<string, ChatState[]> = {};

  list(query: ChatQuery) {
    this.listed.push(query);
    return Promise.resolve({ chats: query.scope ? this.scoped[query.scope.target] ?? [] : this.recent });
  }

  // add is a chat that the daemon has.
  add(change: Partial<ChatState> & { id: string }) {
    const chat = { ...idle, scope: { kind: "global", target: "" }, ...change };
    this.recent = [...this.recent, chat];
    this.snapshots[chat.id] = { chat, messages: [], cursor: "0" };
    return chat;
  }

  create(wanted: NewChat) {
    this.created.push(wanted);
    return this.creations.shift()?.() ?? Promise.resolve(this.add({ id: String(19 + this.created.length), title: wanted.title, unnamed: !!wanted.unnamed, scope: wanted.scope, resumable: false }));
  }

  // What a chat began with, if that isn't what it has now.
  beginnings: Record<string, VoiceMessage[]> = {};

  beginning(chat: string) {
    return Promise.resolve(this.beginnings[chat] ?? this.snapshots[chat].messages);
  }

  readonly renamed: { chat: string; title: string; ifUnnamed?: boolean }[] = [];
  // Each renaming's answer. The chat has the name otherwise.
  renamings: (() => Promise<ChatState>)[] = [];

  rename(chat: string, title: string, options?: { ifUnnamed: boolean }) {
    this.renamed.push({ chat, title, ...options });
    const next = this.renamings.shift();
    if (next) return next();
    const now = { ...this.snapshots[chat].chat, title, unnamed: false };
    this.snapshots[chat] = { ...this.snapshots[chat], chat: now };
    this.recent = this.recent.map(one => one.id === chat ? now : one);
    return Promise.resolve(now);
  }

  open(chat: string) {
    this.opened.push(chat);
    return this.openFails ? Promise.reject(this.openFails) : Promise.resolve(this.snapshots[chat]);
  }

  send(prompt: Prompt) {
    this.sent.push(prompt);
    return this.answers.shift()?.() ?? Promise.resolve({ message: String(9 + this.sent.length) });
  }

  follow(chat: string, cursor: string, listen: (event: FollowEvent) => void) {
    const listener = { chat, cursor, listen };
    this.listeners.push(listener);
    return () => { if (this.listeners.includes(listener)) this.listeners.splice(this.listeners.indexOf(listener), 1); };
  }

  get followed() {
    return this.listeners.map(({ chat }) => chat);
  }

  // Every request to stop the agent's work.
  readonly cancelled: { chat: string; turn: string }[] = [];
  cancels: () => Promise<"cancelled" | "not_running"> = () => Promise.resolve("cancelled");

  cancel(chat: string, turn: string) {
    this.cancelled.push({ chat, turn });
    return this.cancels();
  }

  give(event: FollowEvent) {
    this.listeners.at(0)?.listen(event);
  }

  update(change: Partial<ChatState>, messages: VoiceMessage[] = []) {
    const chat = { ...idle, ...change };
    this.snapshots[7] = { ...this.snapshots[7], chat };
    this.give({ kind: "update", chat, messages, cursor: messages.at(-1)?.id ?? "2" });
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

// What Slop Voice tells of a sound besides its words.
interface Speech {
  speechMs?: number;
  sureToAnswer: boolean;
}

// VoiceBench is a desk whose daemon, Slop Voice and microphone are the test.
export class VoiceBench {
  readonly chat = new TestChat();
  readonly transport = new TestTransport();
  readonly speakers: TestSpeaker[] = [];
  readiness: Readiness = { status: "ready", handsFree: true };
  microphones = 0;
  microphonesOpened = 0;
  // How often the browser was asked for it, refused or not.
  microphonesAsked = 0;
  microphoneFails?: MicrophoneProblem;
  private microphone?: MicrophoneOptions;
  readonly desk: Desk;
  // What a setup check makes a desk of its own from.
  readonly parts: CheckParts;
  private said = 0;
  // Tickets' titles. Others don't exist.
  tickets: Record<string, string> = { 7: "Fix the sweep" };
  // Holds up the answer to what a ticket's title is.
  ticketsFound?: Promise<void>;
  // What the desk asked its page to show.
  readonly shown: string[] = [];
  // What Slop Voice offers, and the device's clock.
  choices: Choices = { choices: [], defaults: { options: {} } };
  now = new Date(2026, 0, 1, 12);
  readonly settings: SettingsStore;
  // The transport's own unless a test takes longer.
  renewAfterMs?: number;

  // store is what another page of the same browser and tab has left.
  constructor(store: KeyValueStore = new MemoryStore()) {
    this.settings = new SettingsStore(store);
    this.transport.choices = () => Promise.resolve(this.choices);
    this.transport.readiness = () => Promise.resolve(this.readiness);
    this.parts = {
      transport: this.transport, settings: this.settings, now: () => this.now, readiness: new ReadinessWatch(this.transport),
      speaker: () => {
        const speaker = new TestSpeaker();
        this.speakers.push(speaker);
        return speaker;
      },
      openMicrophone: options => {
        this.microphonesAsked++;
        if (this.microphoneFails) return Promise.reject(new MicrophoneError(this.microphoneFails));
        this.microphone = options;
        this.microphones++;
        this.microphonesOpened++;
        const release = () => { this.microphones--; };
        return Promise.resolve({ release, finish: () => { release(); return Promise.resolve(); } });
      },
    };
    this.desk = new VoiceDesk({
      ...this.parts, chat: this.chat, storage: store, ticket: async id => {
        await this.ticketsFound;
        return this.tickets[id] ? { title: this.tickets[id] } : "missing";
      },
      repositories: () => Promise.resolve(["slop-factory", "sample"]),
    });
  }

  settle = settle;

  get state() {
    return this.desk.state.snapshot();
  }

  get stream() {
    return this.transport.streams.at(-1)!;
  }

  // A page that goes wherever it is told.
  readonly page = {
    go: (chat: string) => {
      this.shown.push(chat);
      this.desk.select(chat);
      this.desk.setAway(false);
    },
    showList: () => {
      this.shown.push("list");
      this.desk.setAway(true, true);
    },
    hideList: () => {
      this.shown.push("chat");
      this.desk.setAway(false);
    },
  };

  // The page is shown on a chat, connected to Slop Voice.
  async enter(chat = "7") {
    this.desk.enter(this.page);
    this.desk.select(chat);
    await settle();
    this.chat.give({ kind: "status", status: "live" });
    await this.connect();
  }

  async connect() {
    this.said = 0;
    await this.stream.ready(this.renewAfterMs);
    await settle();
  }

  hear(level = 3000) {
    this.microphone!.onAudio(new Int16Array(800).fill(level));
  }

  // Whether what the microphone hears now goes to Slop Voice. It hears more
  // than is dropped after a pause.
  isHeard() {
    const { length } = this.stream.sent;
    for (let i = 0; i < 6; i++) this.hear();
    return this.stream.sent.slice(length).some(m => m.kind === "input_audio");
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

  // They go on after a pause that ended a turn, whose words aren't in yet.
  goesOn() {
    return this.stream.receive({ kind: "speech_started", utterance: this.said + 2 });
  }

  ends() {
    return this.stream.receive({ kind: "turn_ended", utterance: this.said + 1, lastSpeechSample: undefined });
  }

  // Something said hands-free, and written down as text.
  async utters(text: string, doubts: Doubt[] = [], levelDb?: number, speech?: number | Speech) {
    await this.starts();
    await this.ends();
    await this.written(text, doubts, levelDb, speech);
  }

  // Something said, and written down as text.
  async say(text: string, doubts: Doubt[] = [], speech?: Speech) {
    await this.hold();
    this.desk.release();
    await this.written(text, doubts, undefined, speech);
  }

  async written(text: string, doubts: Doubt[] = [], levelDb?: number, speech?: number | Speech) {
    await this.stream.receive({ kind: "transcript", utterance: ++this.said, text, final: true, doubts, levelDb, ...(typeof speech === "number" ? { speechMs: speech } : speech) });
    await settle();
  }

  // The replies that were asked to be read aloud, on this stream.
  get spoken() {
    return this.stream.sent.flatMap(m => m.kind === "speak" && m.source === "reply" ? [m.text] : []);
  }

  // What Slop Voice was told of how long turns took.
  get reported() {
    return this.transport.streams.flatMap(({ sent }) => sent.flatMap(m => m.kind === "turn_report" ? [m] : []));
  }

  // The last thing asked to be said is heard, that long ago.
  sounds(agoMs = 0) {
    const last = this.stream.sent.findLast(m => m.kind === "speak");
    this.speakers.at(-1)!.onAudible(last!.playbackId, agoMs);
    return last!.playbackId;
  }

  // Something said aloud reaches its end, as far as the page is told: the last
  // that was asked for, or another.
  finishes(playbackId = this.stream.sent.findLast(m => m.kind === "speak")!.playbackId, reason: "finished" | "failed" = "finished", failure = reason === "failed" ? "failed" : "") {
    return this.stream.receive({ kind: "playback_ended", playbackId, reason, failure });
  }

  // The reply that was asked for last begins to be played. silent: there is
  // nothing to hear in it.
  async plays({ silent = false } = {}) {
    const last = this.stream.sent.findLast(m => m.kind === "speak" && m.source === "reply");
    if (last?.kind !== "speak") throw new Error("no reply was asked for");
    const { playbackId } = last;
    const pcm = new Uint8Array(new Int16Array(2400).fill(silent ? 0 : 3000).buffer);
    await this.stream.receive({ kind: "speech_audio", playbackId, pcm });
    const speaker = this.speakers.at(-1)!;
    speaker.onAudible(playbackId, 0);
    speaker.onProgress(playbackId, 1200);
    return playbackId;
  }

  // It is heard to its end.
  async playsOut(how?: { silent: boolean }) {
    const playbackId = await this.plays(how);
    await this.finishes(playbackId);
    this.speakers.at(-1)!.onProgress(playbackId, Number.MAX_SAFE_INTEGER); // all that there is
    await settle();
  }

  // The device sounds nothing late, for a test that has only the real clock.
  hasNoLag() {
    Object.defineProperty(this.speakers.at(-1), "lagMs", { value: 0 });
  }

  // The question being read does.
  async endsQuestion(reason: "finished" | "failed" = "finished") {
    const last = this.stream.sent.findLast(m => m.kind === "speak" && m.source === "announcement");
    if (last?.kind !== "speak") throw new Error("nothing was asked");
    await this.finishes(last.playbackId, reason);
    await settle();
  }

  // What was said last, or is still being said, can't be written down.
  isntWrittenDown(reason = "failed") {
    return this.stream.receive({ kind: "input_failed", utterance: this.said + 1, reason });
  }

  // The device takes the microphone away, as for a phone call.
  losesMicrophone() {
    this.microphone!.onLost!();
  }

  // Slop Voice can no longer tell when anyone speaks.
  goesDeaf() {
    return this.stream.receive({ kind: "input_failed", utterance: 0, reason: "failed" });
  }

  // The connection to Slop Voice goes. limit: it has no room for this page.
  loses(why: "lost" | "limit" = "lost") {
    return this.stream.receive(new StreamError(why, why));
  }

  // What the page said of itself.
  get announced() {
    return this.stream.sent.flatMap(m => m.kind === "speak" && m.source === "announcement" ? [m.text] : []);
  }
}
