import {
  microphoneHelp, microphoneProblem, PushToTalk, StreamError, VoiceSession,
  type Doubt, type MicrophoneOptions, type Player, type ReadinessWatch, type SessionEvents, type TalkState, type VoiceTransport,
} from "@slop-factory/voice";
import { Outbox, type ChatName, type Question } from "./outbox";
import { Replies } from "./replies";
import { Store } from "./store";
import { VoiceChatError, type ChatState, type FollowEvent, type VoiceChat, type VoiceMessage } from "./voice_chat";

type Speaker = Player & { unlock(): Promise<void>; close(): Promise<void> };

export interface DeskParts {
  chat: VoiceChat;
  readiness: ReadinessWatch;
  transport: VoiceTransport;
  speaker: () => Speaker;
  // A test's own.
  openMicrophone?: (options: MicrophoneOptions) => Promise<{ release(): void }>;
}

export interface DeskState {
  chat?: ChatState;
  // Why there is no chat.
  problem?: "missing" | "unreachable";
  messages: VoiceMessage[];
  // Whether the chat is being followed, and so whether replies arrive.
  following: Extract<FollowEvent, { kind: "status" }>["status"];
  // The connection to Slop Voice.
  voice: "closed" | "opening" | "open" | "lost";
  talk: TalkState;
  // What was said is being written down.
  transcribing: boolean;
  sending: boolean;
  question?: Question;
  speaking: boolean;
  // The last thing that went wrong, until the next press.
  notice?: string;
}

interface Call {
  session: VoiceSession;
  speaker: Speaker;
  opened: Promise<VoiceSession>;
  // Which chat each utterance without a transcript yet is for.
  readonly said: Map<number, ChatName>;
  readonly playing: Set<string>;
}

const nothing: DeskState = { messages: [], following: "connecting", voice: "closed", talk: "off", transcribing: false, sending: false, speaking: false };

const inputFailures: Record<string, string> = {
  too_long: "That was too long to take in one go, so it wasn’t sent. Try again in shorter parts.",
  disconnected: "The connection was lost before that was written down, so it wasn’t sent. Say it again.",
};

const unrecorded = "Nothing was recorded. Hold until it says Listening, then talk.";
const unread = "Couldn’t read the reply aloud. It’s on screen.";

// VoiceDesk is a spoken conversation with one chat after another. It outlives
// the page that shows it, so that what was said and not yet sent isn't lost
// by looking elsewhere, but the microphone, the sound and the connections
// don't.
export class VoiceDesk {
  readonly state = new Store(nothing);
  readonly level = new Store(0);
  readonly readiness: ReadinessWatch;
  readonly chats: VoiceChat;
  private readonly parts: DeskParts;
  private readonly outbox: Outbox;
  private readonly replies = new Replies();
  private readonly talk: PushToTalk;
  private call?: Call;
  private entered?: () => void;
  // Replaced at each selection, as the same chat may be opened again before
  // it answered the first time.
  private visit?: { id: string; unfollow?: () => void };
  private cursor = "";
  // Replies that came while the user was talking.
  private unsaid: string[] = [];
  private talkingTo?: ChatName;

  constructor(parts: DeskParts) {
    this.parts = parts;
    this.readiness = parts.readiness;
    this.chats = parts.chat;
    this.outbox = new Outbox({
      selected: () => this.visit?.id,
      look: (chat, fresh) => this.look(chat, fresh),
      send: prompt => parts.chat.send(prompt),
      delivered: (chat, message) => { if (chat === this.visit?.id) this.replies.expect(message); },
      changed: () => this.update({ question: this.outbox.question, sending: this.outbox.sending }),
    });
    this.talk = new PushToTalk({
      onState: talk => {
        this.update({ talk });
        if (talk === "off") this.level.set(0);
      },
      onLevel: level => this.level.set(level),
      onProblem: problem => this.update({ notice: microphoneHelp[problem] }),
      openMicrophone: parts.openMicrophone,
    });
  }

  // enter is for as long as the page is shown. The connection is opened
  // before the first press, so that a hold is listening sooner.
  enter() {
    if (this.entered) return;
    const connect = () => {
      const { voice } = this.state.snapshot();
      if (voice === "closed" && this.readiness.snapshot()?.status === "ready" && !this.microphoneProblem()) this.dial("first");
    };
    this.entered = this.readiness.subscribe(connect);
    connect();
  }

  leave() {
    this.entered?.();
    this.entered = undefined;
    this.hangUp();
    this.update({ voice: "closed" });
    this.select(undefined);
  }

  select(id: string | undefined) {
    if (id === this.visit?.id) return;
    this.visit?.unfollow?.();
    this.visit = id ? { id } : undefined;
    this.replies.forget();
    this.stopSpeaking();
    const { chat: _chat, problem: _problem, notice: _notice, ...rest } = this.state.snapshot();
    this.state.set({ ...rest, messages: [], following: "connecting" });
    void this.open();
  }

  // retry opens a chat that couldn't be.
  retry() {
    if (!this.state.snapshot().problem) return;
    this.update({ problem: undefined });
    void this.open();
  }

  microphoneProblem() {
    return this.parts.openMicrophone ? undefined : microphoneProblem();
  }

  // press starts taking down what is said. It also silences a reply, but
  // never stops the agent's work.
  press() {
    const { chat, question } = this.state.snapshot();
    if (!chat || question || this.microphoneProblem()) return;
    this.stopSpeaking();
    this.update({ notice: undefined });
    const call = this.call ?? this.dial("recovery");
    // Browsers allow sound only from the handler of a press.
    call.speaker.unlock().catch(() => { /* the reply is on screen */ });
    this.talkingTo = { id: chat.id, title: chat.title };
    this.talk.press(call.opened);
  }

  release() {
    if (this.talk.state === "off") return;
    const utterance = this.talk.release();
    if (utterance === undefined) this.update({ notice: unrecorded });
    else this.call?.said.set(utterance, this.talkingTo!);
    this.transcribing();
    this.sayUnsaid();
  }

  discard() {
    const { state } = this.talk;
    if (state === "off") return;
    this.talk.discard();
    // The browser's question about the microphone ends the first hold.
    this.update({ notice: state === "opening" ? unrecorded : "Discarded. Nothing was sent." });
    this.sayUnsaid();
  }

  stopSpeaking() {
    this.unsaid = [];
    const { session, playing } = this.call ?? {};
    for (const id of playing ?? []) session!.stopPlayback(id);
  }

  answer(key: number, text: string) {
    this.outbox.answer(key, text);
  }

  forget(key: number) {
    this.outbox.discard(key);
  }

  private update(change: Partial<DeskState>) {
    this.state.set({ ...this.state.snapshot(), ...change });
  }

  private async look(id: string, fresh: boolean) {
    const { chat } = this.state.snapshot();
    if (!fresh && chat?.id === id) return { chat, cursor: this.cursor };
    return this.chats.open(id);
  }

  private async open() {
    const { visit } = this;
    if (!visit) return;
    const { id } = visit;
    try {
      const { chat, messages, cursor } = await this.chats.open(id);
      if (this.visit !== visit) return;
      this.cursor = cursor;
      this.update({ chat, messages });
      visit.unfollow = this.chats.follow(id, cursor, event => { if (this.visit === visit) this.followed(event); });
    } catch (error) {
      if (this.visit !== visit) return;
      const gone = error instanceof VoiceChatError && error.outcome === "refused";
      this.update({ problem: gone ? "missing" : "unreachable" });
    }
  }

  private followed(event: FollowEvent) {
    if (event.kind === "status") {
      this.update({ following: event.status });
      return;
    }
    const { chat, messages } = event;
    this.cursor = event.cursor;
    if (event.kind === "history") {
      this.update({ chat, messages });
    } else {
      const known = this.state.snapshot().messages;
      this.update({ chat, messages: messages.length ? known.concat(messages) : known });
    }
    for (const { requestId, id } of messages) if (requestId) this.outbox.stored(requestId, id);
    // What is new in a history can't be told from what is old.
    if (event.kind === "update") this.hear(chat, messages);
  }

  private hear(chat: ChatState, messages: VoiceMessage[]) {
    for (const { text } of this.replies.take(chat, messages, this.state.snapshot().following === "live")) {
      if (text === undefined) this.update({ notice: "A reply came while this page was disconnected, so it wasn’t read aloud. It’s on screen." });
      else if (this.talk.state === "off") this.say(text);
      else this.unsaid.push(text);
    }
  }

  private sayUnsaid() {
    for (const text of this.unsaid.splice(0)) this.say(text);
  }

  private say(text: string) {
    if (this.state.snapshot().voice !== "open") {
      this.update({ notice: unread });
      return;
    }
    this.call!.playing.add(this.call!.session.speak(text));
    this.update({ speaking: true });
  }

  private dial(reason: "first" | "recovery"): Call {
    const speaker = this.parts.speaker();
    const mine = (act: () => void) => { if (this.call === call) act(); };
    const events: SessionEvents = {
      onTranscript: t => mine(() => { if (t.final) this.heard(t); }),
      onInputFailed: f => mine(() => this.unheard(f)),
      onPlaybackEnded: e => mine(() => this.played(e)),
      onEnded: () => mine(() => this.lost()),
    };
    const session = new VoiceSession({ mode: "push_to_talk", transport: this.parts.transport, player: speaker, ...events });
    const opened = session.start(reason).then(() => session);
    const call: Call = { session, speaker, opened, said: new Map(), playing: new Set() };
    this.call = call;
    this.update({ voice: "opening" });
    opened.then(
      () => mine(() => this.update({ voice: "open" })),
      (error: unknown) => mine(() => {
        this.lost();
        if (error instanceof StreamError && error.failure === "limit") {
          this.update({ notice: "Slop Voice is in use as much as it allows. Try again in a moment." });
        }
      }),
    );
    return call;
  }

  private lost() {
    this.hangUp();
    this.update({ voice: "lost" });
    this.readiness.recheck();
  }

  private hangUp() {
    const { call } = this;
    this.call = undefined;
    this.unsaid = [];
    this.talk.discard();
    call?.session.close();
    call?.speaker.close().catch(() => { /* already closed */ });
    this.update({ transcribing: false, speaking: false });
  }

  private transcribing() {
    this.update({ transcribing: !!this.call?.said.size });
  }

  private heard({ utterance, text, doubts }: { utterance: number; text: string; doubts: Doubt[] }) {
    const chat = this.call!.said.get(utterance);
    this.call!.said.delete(utterance);
    this.transcribing();
    if (!chat) return;
    if (text.trim()) this.outbox.add({ chat, text: text.trim(), doubts });
    else this.update({ notice: "No words were heard, so nothing was sent. Try again." });
  }

  private unheard({ utterance, reason }: { utterance: number; reason: string }) {
    // It can fail while it is still being said.
    if (!this.call!.said.delete(utterance)) this.talk.discard();
    this.transcribing();
    this.update({ notice: inputFailures[reason] ?? "Couldn’t write that down, so it wasn’t sent. Try again." });
  }

  private played({ playbackId, reason }: { playbackId: string; reason: string }) {
    const { playing } = this.call!;
    playing.delete(playbackId);
    this.update({ speaking: playing.size > 0, ...(reason === "failed" ? { notice: unread } : {}) });
  }
}
