import {
  keepScreenOn, microphoneHelp, microphoneProblem, StreamError, Talk, VoiceSession,
  type Doubt, type MicrophoneOptions, type Mode, type Player, type ReadinessWatch, type Sensitivity, type SessionEvents, type TalkState, type VoiceTransport,
} from "@slop-factory/voice";
import { Outbox, type ChatName, type Question } from "./outbox";
import { Replies } from "./replies";
import { spokenOrder } from "./spoken_order";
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

// A turn, by the chat it is in.
export interface Turn {
  chat: ChatName;
  turn: string;
}

// Why it isn't clear that a turn is to be cancelled. misheard: the words are
// in doubt. just_began: another may have been running as the user spoke.
export type CancelDoubt = "misheard" | "just_began";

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
  // Set for as long as a hands-free conversation goes on. hearing: the user
  // is talking.
  hands?: { muted: boolean; hearing: boolean };
  sensitivity: Sensitivity;
  // What was said is being written down.
  transcribing: boolean;
  sending: boolean;
  question?: Question;
  // A spoken cancellation to ask about first.
  doubtfulCancel?: Turn & { why: CancelDoubt };
  cancelling: boolean;
  speaking: boolean;
  // The last thing that went wrong, until the next press.
  notice?: string;
}

// What the user was looking at as an utterance began.
interface Said {
  chat: ChatName;
  turn?: string;
  // The turn had only just changed, so another may have been meant.
  recent?: boolean;
}

interface Call {
  session: VoiceSession;
  speaker: Speaker;
  opened: Promise<VoiceSession>;
  // The utterances without a transcript yet.
  readonly said: Map<number, Said>;
  // The one the user is in the middle of, hands-free.
  hearing?: Said & { utterance: number };
  readonly playing: Set<string>;
}

const nothing: DeskState = { messages: [], following: "connecting", voice: "closed", talk: "off", sensitivity: "normal", transcribing: false, sending: false, cancelling: false, speaking: false };

const inputFailures: Record<string, string> = {
  too_long: "That was too long to take in one go, so it wasn’t sent. Try again in shorter parts.",
  disconnected: "The connection was lost before that was written down, so it wasn’t sent. Say it again.",
};

// What ends a hands-free conversation. microphone: it was refused or taken
// away. deaf: Slop Voice can't tell when someone speaks. closed: the chat
// takes no more prompts.
type HandsFreeEnd = "user" | "hidden" | "lost" | "microphone" | "deaf" | "closed";

const endings: Partial<Record<HandsFreeEnd, string>> = {
  hidden: "Hands-free ended, as this page was out of sight. Start it again to go on.",
  deaf: "Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.",
};

// Hands-free, speech is noticed a little after it began.
const NOTICED_WITHIN_MS = 2000;

const unfinished = "What you were saying was dropped. Nothing of it was sent.";

const unrecorded = "Nothing was recorded. Hold until it says Listening, then talk.";
const unread = "Couldn’t read the reply aloud. It’s on screen.";

// closed is what keeps even a working voice from a chat.
export function closed({ chat, following }: Pick<DeskState, "chat" | "following">) {
  if (chat?.archived) return "archived";
  if (chat?.workspaceUnavailable) return "read_only";
  return following === "unavailable" ? "gone" : undefined;
}

// VoiceDesk is a spoken conversation with one chat after another. It outlives
// the page that shows it, so that what was said and not yet sent isn't lost
// by looking elsewhere, but the microphone and the sound don't. Nor does a
// connection, but to wait for the transcript of what was said.
export class VoiceDesk {
  readonly state = new Store(nothing);
  readonly level = new Store(0);
  readonly readiness: ReadinessWatch;
  readonly chats: VoiceChat;
  private readonly parts: DeskParts;
  private readonly outbox: Outbox;
  private readonly replies = new Replies();
  private readonly talk: Talk;
  private call?: Call;
  // Calls that have ended but for a transcript still to come.
  private readonly leaving = new Set<Call>();
  private letGo?: () => void;
  private entered?: () => void;
  // Replaced at each selection, as the same chat may be opened again before
  // it answered the first time.
  private visit?: { id: string; unfollow?: () => void };
  private cursor = "";
  // When the turn that is running last changed, by performance.now().
  private turnChanged = -Infinity;
  // Replies that came while the user was talking.
  private unsaid: string[] = [];
  private talkingTo?: Said;

  constructor(parts: DeskParts) {
    this.parts = parts;
    this.readiness = parts.readiness;
    this.chats = parts.chat;
    this.outbox = new Outbox({
      selected: () => this.visit?.id,
      look: (chat, fresh) => this.look(chat, fresh),
      send: prompt => parts.chat.send(prompt),
      delivered: (chat, message) => { if (chat === this.visit?.id) this.replies.expect(message); },
      changed: () => {
        this.update({ question: this.outbox.question, sending: this.outbox.sending });
        this.tune();
      },
    });
    this.talk = new Talk({
      onState: talk => {
        this.update({ talk });
        if (talk === "off") this.level.set(0);
      },
      onLevel: level => this.level.set(level),
      onProblem: problem => {
        this.endHandsFree("microphone");
        this.update({ notice: microphoneHelp[problem] });
      },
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
    this.endHandsFree("user");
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
    const { chat: _chat, problem: _problem, notice: _notice, doubtfulCancel: _cancel, ...rest } = this.state.snapshot();
    this.state.set({ ...rest, messages: [], following: "connecting" });
    this.tune();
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
    if (this.state.snapshot().hands || !this.canTalk()) return;
    this.stopSpeaking();
    this.update({ notice: undefined });
    const call = this.call ?? this.dial("recovery");
    // Browsers allow sound only from the handler of a press.
    call.speaker.unlock().catch(() => { /* the reply is on screen */ });
    this.talkingTo = this.facing();
    this.talk.open(call.opened);
  }

  private canTalk() {
    const { chat, question, doubtfulCancel } = this.state.snapshot();
    return !!chat && !question && !doubtfulCancel && !this.microphoneProblem();
  }

  private facing(): Said {
    const { chat } = this.state.snapshot();
    return { chat: { id: chat!.id, title: chat!.title }, turn: chat!.working ? chat!.turn : undefined };
  }

  // startHandsFree keeps the microphone open until it is muted or ended, so
  // call it from the handler of a press.
  startHandsFree() {
    const { hands, talk, transcribing, voice } = this.state.snapshot();
    const readiness = this.readiness.snapshot();
    if (hands || talk !== "off" || transcribing || !this.canTalk() || readiness?.status !== "ready" || !readiness.handsFree) return;
    this.hangUp();
    const call = this.dial(voice === "lost" ? "recovery" : "first", "hands_free");
    call.speaker.unlock().catch(() => { /* the reply is on screen */ });
    const screen = keepScreenOn();
    const hidden = () => { if (document.hidden) this.endHandsFree("hidden"); };
    document.addEventListener("visibilitychange", hidden);
    this.letGo = () => {
      screen();
      document.removeEventListener("visibilitychange", hidden);
    };
    this.update({ hands: { muted: false, hearing: false }, notice: undefined });
    this.tune();
  }

  // endHandsFree is the one way out of it. It never stops the agent's work,
  // and what was said to its end is still sent.
  endHandsFree(why: HandsFreeEnd = "user") {
    const { hands } = this.state.snapshot();
    if (!hands) return;
    this.update({ hands: undefined });
    this.letGo!();
    this.talk.discard();
    this.stopSpeaking();
    this.update({ notice: endings[why] ?? (hands.hearing ? unfinished : undefined) });
    if (why === "lost") return;
    this.hangUp();
    if (this.entered) this.dial("first");
  }

  mute(muted: boolean) {
    const { hands } = this.state.snapshot();
    if (!hands || hands.muted === muted) return;
    this.update({ hands: { ...hands, muted }, notice: undefined });
    this.tune();
  }

  setSensitivity(sensitivity: Sensitivity) {
    this.update({ sensitivity });
    this.call?.session.setSensitivity(sensitivity);
  }

  // tune has a hands-free microphone open only while what it hears is wanted.
  // A question is answered on screen, but may come while the user is already
  // saying the next thing: they get to finish it.
  private tune() {
    const { hands, chat, question, doubtfulCancel } = this.state.snapshot();
    if (!hands) return;
    if (closed(this.state.snapshot())) {
      this.endHandsFree("closed");
      return;
    }
    const asking = question ?? doubtfulCancel;
    const wanted = chat && !hands.muted && (!asking || hands.hearing);
    if (wanted && this.talk.state === "off") this.talk.open(this.call!.opened);
    if (wanted || this.talk.state === "off") return;
    this.talk.discard();
    this.finishHearing();
    if (hands.hearing) this.update({ notice: unfinished });
  }

  private startHearing(call: Call, utterance: number) {
    call.hearing = { ...this.facing(), utterance, recent: performance.now() - this.turnChanged < NOTICED_WITHIN_MS };
    this.update({ hands: { ...this.state.snapshot().hands!, hearing: true }, notice: undefined });
  }

  private finishHearing() {
    if (this.call) this.call.hearing = undefined;
    const { hands } = this.state.snapshot();
    if (hands?.hearing) this.update({ hands: { ...hands, hearing: false } });
  }

  // turnEnded is hands-free's release.
  private turnEnded(call: Call, utterance: number) {
    const { hearing } = call;
    if (hearing?.utterance !== utterance) return;
    call.said.set(utterance, hearing);
    this.finishHearing();
    this.transcribing();
    this.tune();
  }

  // cancelTurn stops the agent's work on one turn, and is the only thing that
  // does. It is for a turn the user has seen running, so that one which began
  // as they reached for the button is left alone.
  async cancelTurn({ chat, turn }: Turn) {
    const { chat: shown, cancelling } = this.state.snapshot();
    if (cancelling) return;
    const waiting = shown?.id === chat.id ? shown.queued.length : 0;
    this.update({ cancelling: true, doubtfulCancel: undefined, notice: undefined });
    let notice = "That turn had already ended. Nothing was cancelled.";
    try {
      if (await this.chats.cancel(chat.id, turn) === "cancelled") {
        notice = "The turn was cancelled." + (waiting ? ` What was waiting behind it (${waiting}) was dropped too.` : "");
      }
    } catch {
      notice = "Couldn’t confirm that the turn was cancelled. Check whether the agent is still working, then try again.";
    }
    if (this.visit?.id !== chat.id) notice = `In “${chat.title}”: ${notice}`;
    this.update({ cancelling: false, notice });
    this.tune();
  }

  keepTurn() {
    this.update({ doubtfulCancel: undefined, notice: "Nothing was cancelled." });
    this.tune();
  }

  release() {
    if (this.talk.state === "off") return;
    const utterance = this.talk.finish();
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
      this.tune();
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
      this.tune();
      return;
    }
    const { chat, messages } = event;
    this.cursor = event.cursor;
    const before = this.state.snapshot().chat;
    if (before?.working !== chat.working || before.turn !== chat.turn) this.turnChanged = performance.now();
    if (event.kind === "history") {
      this.update({ chat, messages });
    } else {
      const known = this.state.snapshot().messages;
      this.update({ chat, messages: messages.length ? known.concat(messages) : known });
    }
    this.tune();
    for (const { requestId, id } of messages) if (requestId) this.outbox.stored(requestId, id);
    // What is new in a history can't be told from what is old.
    if (event.kind === "update") this.hear(chat, messages);
  }

  private hear(chat: ChatState, messages: VoiceMessage[]) {
    for (const { text } of this.replies.take(chat, messages, this.state.snapshot().following === "live")) {
      if (text === undefined) this.update({ notice: "A reply came while this page was disconnected, so it wasn’t read aloud. It’s on screen." });
      // Hands-free, the player waits for the user to finish.
      else if (this.talk.state === "off" || this.state.snapshot().hands) this.say(text);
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

  private dial(reason: "first" | "recovery", mode: Mode = "push_to_talk"): Call {
    const speaker = this.parts.speaker();
    const mine = (act: () => void) => { if (this.call === call) act(); };
    const events: SessionEvents = {
      onSpeechStarted: e => mine(() => { if (mode === "hands_free") this.startHearing(call, e.utterance); }),
      onTurnEnded: e => mine(() => this.turnEnded(call, e.utterance)),
      onTranscript: t => { if (t.final) this.heard(call, t); },
      onInputFailed: f => this.unheard(call, f),
      onPlaybackEnded: e => mine(() => this.played(e)),
      onEnded: () => mine(() => this.lost()),
    };
    const session = new VoiceSession({ mode, transport: this.parts.transport, player: speaker, ...events });
    session.setSensitivity(this.state.snapshot().sensitivity);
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
    const { notice } = this.state.snapshot();
    this.endHandsFree("lost");
    this.update({ notice });
    this.hangUp();
    this.update({ voice: "lost" });
    this.readiness.recheck();
  }

  // hangUp ends the call, but for the transcripts of what was already said.
  private hangUp() {
    const { call } = this;
    this.call = undefined;
    this.unsaid = [];
    this.talk.discard();
    this.update({ speaking: false });
    if (!call) return;
    for (const id of call.playing) call.session.stopPlayback(id);
    this.leaving.add(call);
    this.settle(call);
    this.transcribing();
  }

  private settle(call: Call) {
    if (this.leaving.has(call) && !call.said.size) this.close(call);
  }

  private close(call: Call) {
    this.leaving.delete(call);
    call.session.close();
    call.speaker.close().catch(() => { /* already closed */ });
  }

  private transcribing() {
    const calls = [...this.leaving, ...(this.call ? [this.call] : [])];
    this.update({ transcribing: calls.some(({ said }) => said.size > 0) });
  }

  private heard(call: Call, { utterance, text, doubts }: { utterance: number; text: string; doubts: Doubt[] }) {
    const said = call.said.get(utterance);
    if (!said) return;
    this.written(call, utterance);
    const words = text.trim();
    switch (words && spokenOrder(words)) {
      case "":
        // An open microphone takes a cough for speech now and then.
        if (!this.state.snapshot().hands) this.update({ notice: "No words were heard, so nothing was sent. Try again." });
        break;
      case "cancel":
        this.cancelSpoken(said, doubts.length > 0);
        break;
      case "quiet":
        this.stopSpeaking();
        this.update({ notice: said.turn ? "The agent is still working. To stop that, say “cancel the turn” or use Cancel turn." : "Nothing was sent." });
        break;
      default:
        this.outbox.add({ chat: said.chat, text: words, doubts });
    }
  }

  private written(call: Call, utterance: number) {
    const was = call.said.delete(utterance);
    this.transcribing();
    this.settle(call);
    return was;
  }

  private cancelSpoken({ chat, turn, recent }: Said, doubtful: boolean) {
    this.stopSpeaking();
    if (!turn) {
      this.update({ notice: "The agent wasn’t working on anything, so nothing was cancelled." });
    } else if (doubtful || recent) {
      this.update({ doubtfulCancel: { chat, turn, why: doubtful ? "misheard" : "just_began" } });
      this.tune();
    } else {
      void this.cancelTurn({ chat, turn });
    }
  }

  private unheard(call: Call, { utterance, reason }: { utterance: number; reason: string }) {
    if (utterance === 0) {
      if (call === this.call) this.endHandsFree("deaf");
      return;
    }
    // It can fail while it is still being said.
    if (!this.written(call, utterance) && call === this.call) {
      if (this.state.snapshot().hands) this.finishHearing();
      else this.talk.discard();
    }
    this.tune();
    this.update({ notice: inputFailures[reason] ?? "Couldn’t write that down, so it wasn’t sent. Try again." });
  }

  private played({ playbackId, reason }: { playbackId: string; reason: string }) {
    const { playing } = this.call!;
    playing.delete(playbackId);
    this.update({ speaking: playing.size > 0, ...(reason === "failed" ? { notice: unread } : {}) });
  }
}
