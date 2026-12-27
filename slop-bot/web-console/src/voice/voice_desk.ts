import type { KeyValueStore } from "@slop-factory/storage";
import {
  Backoff, keepScreenOn, lostTone, microphoneHelp, microphoneProblem, onReturn, Redialer, StreamError, Talk, UsualLevel, VoiceSession,
  type Doubt, type Listening, type MicrophoneOptions, type Mode, type Player, type ReadinessWatch, type Sensitivity, type SessionEvents, type SpeechClass, type TalkState, type VoiceTransport,
} from "@slop-factory/voice";
import { AnswerWindow } from "./answer_window";
import { isEcho, type Aloud } from "./echo";
import { Held, strayIn, type HeldFor, type HeldWords, type Stray } from "./held";
import { HeldNews } from "./held_news";
import { heldOrder, orderIn } from "./held_orders";
import { Outbox, type ChatName, type Delivery, type Question, type Utterance } from "./outbox";
import { Namer } from "./namer";
import { impersonal, Personal, type PersonalState } from "./personal";
import { isOnlyChoice, mayGoOn, parseAnswer, parseCommand } from "./phrases";
import { askAgain, askAloud, hint, isChoosing } from "./questions";
import { isYesOrNo, Repeats } from "./repeats";
import { Replies } from "./replies";
import { deaf } from "./services";
import type { Overrides } from "./settings";
import type { SettingsStore } from "./settings_store";
import { mayBeStop, spokenOrder } from "./spoken_order";
import { SpokenRequest, type Words } from "./spoken_request";
import { Store } from "./store";
import { Switchboard, type CommandQuestion, type Renamed } from "./switchboard";
import { TurnTimes } from "./turn_times";
import { Unconfirmed, type Sending } from "./unconfirmed";
import { VoiceChatError, type ChatState, type FollowEvent, type VoiceChat, type VoiceMessage } from "./voice_chat";
import { arrival, inParts, type TicketTitle } from "./wording";

type Speaker = Player & { unlock(): Promise<void>; close(): Promise<void> };

export interface DeskParts {
  chat: VoiceChat;
  readiness: ReadinessWatch;
  transport: VoiceTransport;
  speaker: () => Speaker;
  // What Console knows, for finding and naming chats.
  ticket: (id: string) => Promise<TicketTitle>;
  repositories: () => Promise<string[]>;
  settings: SettingsStore;
  // Lasts as long as the browser's tab.
  storage: KeyValueStore;
  // A test's own.
  now?: () => Date;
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
  // The chat has been out of reach for too long to go on talking to it.
  cutOff: boolean;
  // The connection to Slop Voice. It comes back by itself after a loss.
  voice: "closed" | "opening" | "open" | "lost";
  // What had gone is back, but for the microphone, until the next press.
  recovered: boolean;
  // What is typed in place of talking. Offered once voice couldn't be used.
  draft?: string;
  // The replies that should have been read aloud and weren't, by message.
  unspoken: readonly string[];
  // Something sent before the page was reloaded may not have arrived.
  unsure: boolean;
  talk: TalkState;
  // Set for as long as a hands-free conversation goes on. hearing: the user
  // is talking.
  hands?: { muted: boolean; hearing: boolean };
  // How this conversation is heard and spoken.
  personal: PersonalState;
  // The messages read aloud, by ID, the latest last.
  told: string[];
  // What was said is being written down.
  transcribing: boolean;
  sending: boolean;
  question?: Question;
  // What was heard hands-free and not sent, as nobody may have meant it.
  held: readonly HeldWords[];
  // What was, and was dismissed or left there. It isn't only this chat's.
  unsent: readonly HeldWords[];
  // A spoken cancellation to ask about first.
  doubtfulCancel?: Turn & { why: CancelDoubt };
  cancelling: boolean;
  // About a command to the page. It comes before the other.
  command?: CommandQuestion;
  // A chat is being looked for or made.
  seeking: boolean;
  // Something is being read aloud. reading: it is a reply.
  speaking: boolean;
  reading: boolean;
  // What the page last said of itself, until the next press.
  announcement?: string;
  // How many chats the page has named by itself, for a list to know of it.
  named: number;
  // The chat that was renamed last, if that can be undone.
  renamed?: Renamed;
  // The last thing that went wrong, until the next press.
  notice?: string;
}

// What the user was looking at as an utterance began.
interface Said {
  chat: ChatName;
  turn?: string;
  // The turn had only just changed, so another may have been meant.
  recent?: boolean;
  // The question it answers, if one was open when it was begun. It is never
  // sent to the agent.
  answers?: string;
  // The question that was being read out as it began, hands-free, and which an
  // order to stop drops. Nothing else that it says counts.
  over?: string;
  // Hands-free, a "yes" or "no" may be the last answer said again.
  repeats?: boolean;
  // Hands-free, what it is part of.
  request?: SpokenRequest;
  // Hands-free, the newest that was held back, and what the page was saying.
  held?: number;
  page?: Aloud[];
}

interface Call {
  session: VoiceSession;
  mode: Mode;
  speaker: Speaker;
  opened: Promise<VoiceSession>;
  // The utterances without a transcript yet.
  readonly said: Map<number, Said>;
  // The one the user is in the middle of, hands-free.
  hearing?: Said & { utterance: number };
  readonly playing: Map<string, Playing>;
  // What the session was last told, which begins with none of it.
  sensitivity: Sensitivity;
  listening: string;
  readonly usual: UsualLevel;
}

interface Playing {
  words: Words;
  // Whether it may turn out to be a milestone.
  milestone: boolean;
  // Known just before it is heard.
  prepared?: SpeechClass;
}

// Whether a hands-free microphone is on and heard, on and ignored, or off.
type Listens = "yes" | "paused" | "no";

// What the desk needs of the page that shows it.
export interface DeskPage {
  // Shows a chat, as if the user had chosen it.
  go: (chat: string) => void;
  showList: (chat: string) => void;
}

const nothing: DeskState = { messages: [], held: [], unsent: [], following: "connecting", cutOff: false, voice: "closed", recovered: false,
  unspoken: [], unsure: false, talk: "off", personal: impersonal, told: [],
  transcribing: false, sending: false, cancelling: false, seeking: false, named: 0, speaking: false, reading: false };

const untold = JSON.stringify({ profile: "", names: [], consents: [] } satisfies Listening);

const inputFailures: Record<string, string> = {
  too_long: "That was too long to take in one go, so it wasn’t sent. Try again in shorter parts.",
  disconnected: "The connection was lost before that was written down, so it wasn’t sent. Say it again.",
  consent_needed: "That wasn’t sent, as you haven’t allowed your voice to go to the transcription service.",
  no_such_profile: "That wasn’t sent, as Slop Voice no longer offers the transcription service you chose.",
};

const outputFailures: Record<string, string> = {
  consent_needed: "The reply wasn’t read aloud, as you haven’t allowed a service that it needs. It’s on screen.",
  no_such_profile: "The reply wasn’t read aloud, as Slop Voice no longer offers the speaking service you chose. It’s on screen.",
};

// With "some" progress, there is a milestone at most this often.
const MILESTONE_EVERY_MS = 60_000;
// A message that nothing follows for this long isn't the reply.
const SETTLED_MS = 3000;

// What ends a hands-free conversation. microphone: it was refused or taken
// away. deaf: Slop Voice can't tell when someone speaks. closed: the chat
// takes no more prompts. cut_off: it is out of reach.
type HandsFreeEnd = "user" | "hidden" | "lost" | "microphone" | "deaf" | "closed" | "cut_off";

const endings: Partial<Record<HandsFreeEnd, string>> = {
  hidden: "Hands-free ended, as this page was out of sight. Start it again to go on.",
  deaf: "Slop Voice can’t tell when you speak right now, so hands-free ended. You can still hold the button to talk.",
  cut_off: "Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.",
};

// Shorter than this, what was said meanwhile gets through all the same.
const CUT_OFF_MS = 10_000;

// Hands-free, speech is noticed a little after it began.
const NOTICED_WITHIN_MS = 2000;

// What may be only the start of a command waits this long for the rest, as
// people go on within a second nearly every time a pause cuts what they say.
const GOES_ON_WITHIN_MS = 1000;

// For this long after it has said something, what is heard may still be that.
const ECHOES_FOR_MS = 1000;

const unfinished = "What you were saying was dropped. Nothing of it was sent.";

const notAnEchoedYes = "That may have been this page’s own words, so it didn’t count. Say “yes” to agree, or answer on screen.";
const alreadyGone = "That one had already gone.";

const unrecorded = "Nothing was recorded. Hold until it says Listening, then talk.";
// The same until something else is asked, whatever is typed meanwhile.
const identity = ({ command, question }: Pick<DeskState, "command" | "question">) =>
  command ? "command " + command.key : question && JSON.stringify([question.key, question.why, question.doubts]);

const unread = "Couldn’t read the reply aloud. It’s on screen.";
const full = "Slop Voice is in use as much as it allows. This page keeps trying.";

// Hands-free, what may not have been the user doesn't answer a question.
// A question with such words in it could be taken for an order to drop it, by
// its own echo. "Start" and the like are what "stop" is heard as.
const likeAnOrder = /stop|cancel|quiet|silence|shush|\b(?:start|step|top)/i;

const notAnAnswer: Record<Stray, string> = {
  distant: "That was much quieter than you usually are, so it didn’t answer the question. Say it again, or answer on screen.",
  brief: "That was too short to be sure of, so it didn’t answer the question. Say it again, or answer on screen.",
  made_up: "That didn’t sound like an answer, so nothing was done. Say it again, or answer on screen.",
  stop: "That may have been “Stop”, so it didn’t answer the question. Say “no”, or answer on screen.",
};

function isScrap({ mode, usual }: Call, speechMs?: number, level?: number) {
  return mode === "hands_free" && speechMs !== undefined && level !== undefined && usual.isScrap(speechMs, level);
}

// isNobodys reports whether words that are held back needn't be shown. An order
// or an answer is: whoever gave it has to know that it wasn't taken.
function isNobodys(words: Utterance, why: HeldFor) {
  const { text, scrap } = words;
  return !!scrap && (why === "brief" || why === "made_up" || why === "distant") &&
    !spokenOrder(text) && !mayBeStop(text, true) && !isYesOrNo(text) && !orderIn(words);
}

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
  private readonly held = new Held(() => this.update({ held: this.held.all, unsent: this.held.unsent }));
  private readonly heldNews = new HeldNews(count => this.speak({
    text: count > 1 ? `${count} messages weren’t sent.` : "One message wasn’t sent.", source: "announcement", aside: true,
  }));
  // The page shows all that is held.
  private listing = false;
  readonly switchboard: Switchboard;
  private readonly namer: Namer;
  private page?: DeskPage;
  private readonly personal: Personal;
  private readonly replies = new Replies();
  private readonly times = new TurnTimes(report => this.call?.session.reportTurn(report) ?? false);
  private settling?: ReturnType<typeof setTimeout>;
  // When a milestone was last said, by performance.now().
  private milestoneAt = -Infinity;
  private readonly talk: Talk;
  private readonly redialer: Redialer;
  private readonly unconfirmed: Unconfirmed;
  private call?: Call;
  // The last call's, for the next: a browser that let it sound may not let a
  // new one without a tap.
  private spare?: Speaker;
  // Calls that have ended but for a transcript still to come.
  private readonly leaving = new Set<Call>();
  private letGo?: () => void;
  private entered?: () => void;
  // Replaced at each selection, as the same chat may be opened again before
  // it answered the first time.
  private visit?: { id: string; unfollow?: () => void; arrived?: "switched" | "created"; attempt?: object };
  private cursor = "";
  private cutting?: ReturnType<typeof setTimeout>;
  private readonly waiting = new Set<ReturnType<typeof setTimeout>>();
  private reopening?: ReturnType<typeof setTimeout>;
  private readonly reopen = new Backoff();
  // What was typed to each chat and not sent. Only ever in memory.
  private readonly drafts = new Map<string, string>();
  // When the turn that is running last changed, by performance.now().
  private turnChanged = -Infinity;
  // What came to be read aloud while the user was talking.
  private unsaid: Words[] = [];
  private talking?: Said;
  // What the user is asking hands-free, or asked and heard nothing back on.
  private request?: SpokenRequest;
  // The chat before this one.
  private before?: ChatName;
  private created?: string;
  // How far each chat had got when the user left it.
  private readonly left = new Map<string, string>();
  // The question last read aloud, and the one that was answered unclearly.
  private asked?: string;
  private unclear?: string;
  // Hands-free, when what is heard answers the question that is open.
  private readonly window = new AnswerWindow();
  // The question read out last. stoppable: "stop" said over it drops it.
  private reading?: { id: string; words: Words; stoppable: boolean };
  private readonly repeats = new Repeats();
  // The page shows something else than the chat, such as the list of them.
  private away = false;
  // What the page said last, and when that ended, by performance.now().
  private lastAloud?: Aloud & { at: number };

  constructor(parts: DeskParts) {
    this.parts = parts;
    this.readiness = parts.readiness;
    this.chats = parts.chat;
    this.personal = new Personal({
      store: parts.settings, transport: parts.transport, readiness: parts.readiness, now: parts.now ?? (() => new Date()),
      changed: () => this.personalised(),
    });
    this.unconfirmed = new Unconfirmed(parts.storage);
    this.redialer = new Redialer({
      readiness: parts.readiness, ready: () => this.canConnect(),
      dial: reason => { this.dial(reason); },
    });
    this.outbox = new Outbox({
      selected: () => this.visit?.id,
      look: (chat, fresh) => this.look(chat, fresh),
      send: prompt => parts.chat.send(prompt),
      sending: ({ chat, requestId }, cursor) => this.unconfirmed.add({ chat, requestId, cursor }),
      settled: requestId => this.unconfirmed.remove(requestId),
      delivered: delivery => this.delivered(delivery),
      changed: () => this.changed(),
    });
    this.switchboard = new Switchboard({
      chats: parts.chat, repositories: parts.repositories, ticket: parts.ticket,
      here: () => this.state.snapshot().chat,
      before: () => this.before,
      go: (chat, created) => {
        if (created) this.created = chat;
        this.page?.go(chat);
      },
      showList: () => { if (this.visit) this.page?.showList(this.visit.id); },
      renamed: chat => this.retitle(chat),
      tell: text => this.announce(text),
      send: (said, read) => {
        // The switch itself, sent at a tap, is nothing else that they asked.
        if (!read) this.repeats.movedOn();
        this.toAgent(said, read);
      },
      sendHeld: key => this.sendHeld(key),
      dismissHeld: (key, all) => this.dismissAloud(key, all),
      changed: () => this.changed(),
    });
    this.namer = new Namer({
      chats: parts.chat, recent: () => this.switchboard.recent(),
      suggest: (opening, signal) => parts.transport.suggestNames({ ...opening, consents: parts.settings.consents() }, signal),
      idle: () => {
        const { hands, talk, transcribing, sending } = this.state.snapshot();
        return !(hands ? hands.hearing : talk !== "off") && !this.call?.playing.size && !transcribing && !sending;
      },
      named: chat => {
        this.retitle(chat);
        this.update({ named: this.state.snapshot().named + 1 });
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
        this.update({ notice: microphoneHelp[problem], draft: this.state.snapshot().draft ?? "" });
      },
      openMicrophone: parts.openMicrophone,
    });
  }

  // enter is for as long as the page is shown. The connection is opened
  // before the first press, so that a hold is listening sooner.
  enter(page: DeskPage) {
    this.page = page;
    if (this.entered) return;
    const watched = this.readiness.subscribe(() => this.offerText());
    const returned = onReturn(() => { if (this.state.snapshot().problem === "unreachable") void this.open(); });
    const turned = () => this.restHeld();
    document.addEventListener("visibilitychange", turned);
    this.entered = () => {
      document.removeEventListener("visibilitychange", turned);
      watched();
      returned();
      this.redialer.stop();
    };
    this.personal.start();
    this.redialer.start();
    this.offerText();
    void this.namer.sweep();
  }

  private retitle({ id, title, unnamed }: ChatState) {
    const { chat } = this.state.snapshot();
    if (chat?.id === id) this.update({ chat: { ...chat, title, unnamed } });
  }

  private canConnect() {
    return this.ready()?.status === "ready" && !this.microphoneProblem();
  }

  // ready is whether this conversation can use voice.
  ready() {
    return this.personal.ready();
  }

  // personalised passes on how the conversation is to be heard from now on.
  private personalised() {
    const { state } = this.personal;
    const { quiet } = this.state.snapshot().personal;
    this.update({ personal: state });
    if (state.quiet && !quiet) this.quieten();
    if (this.call) this.tell(this.call);
    this.tune();
    this.redialer.check();
    if (this.entered) this.offerText();
  }

  // quieten is for when quiet hours begin in the middle of something.
  private quieten() {
    this.dropUnsaid(({ wanted }) => !wanted);
    const { session, playing } = this.call ?? {};
    for (const [id, { words }] of playing ?? []) if (!words.wanted) session!.stopPlayback(id);
  }

  // tell passes on only what has changed, as this is asked every minute.
  private tell(call: Call) {
    const { sensitivity } = this.personal.state.settings;
    if (sensitivity !== call.sensitivity) call.session.setSensitivity(sensitivity);
    call.sensitivity = sensitivity;
    const listening = this.personal.listening();
    const key = JSON.stringify(listening);
    if (key !== call.listening) call.session.setListening(listening);
    call.listening = key;
  }

  leave() {
    this.entered?.();
    this.entered = undefined;
    this.personal.stop();
    this.namer.rest();
    this.endHandsFree("user");
    this.page = undefined;
    // Whoever comes back later may not know what was asked.
    this.hush();
    this.hangUp();
    this.spare?.close().catch(() => { /* already closed */ });
    this.spare = undefined;
    this.update({ voice: "closed", recovered: false });
    this.select(undefined);
  }

  // unlock lets the page speak: a browser allows it only from a tap's handler.
  unlock() {
    this.call?.speaker.unlock().catch(() => { /* what is said is on screen */ });
  }

  // news is what is worth knowing of a chat before going back to it.
  news(chat: ChatState): "waiting" | "working" | "new" | undefined {
    if (this.outbox.waits(chat.id)) return "waiting";
    if (chat.working) return "working";
    const left = this.left.get(chat.id);
    return left !== undefined && chat.id !== this.visit?.id && left !== chat.activity ? "new" : undefined;
  }

  // select moves to a chat, which is announced unless it is the first.
  select(id: string | undefined) {
    const last = this.visit;
    if (id === last?.id) return;
    last?.unfollow?.();
    clearTimeout(this.reopening);
    this.stopWaiting();
    this.reopen.reset();
    this.stopCutting();
    const { chat, draft, problem: _problem, notice: _notice, announcement: _announcement, doubtfulCancel: _cancel, ...rest } = this.state.snapshot();
    if (last && chat) this.left.set(chat.id, chat.activity);
    if (last && chat && id) this.before = { id: chat.id, title: chat.title };
    this.visit = id ? { id, arrived: this.created === id ? "created" : last && "switched" } : undefined;
    this.created = undefined;
    this.replies.forget();
    this.times.forget();
    this.stopSpeaking();
    this.request = undefined;
    this.held.clear();
    this.window.close();
    this.milestoneAt = -Infinity;
    this.state.set({ ...rest, chat: undefined, messages: [], held: [], unsent: this.held.unsent, told: [], following: "connecting", cutOff: false, unspoken: [], unsure: false,
      draft: this.draftOf(id) ?? (draft === undefined ? undefined : "") });
    this.personal.select(id);
    this.switchboard.reset();
    void this.open();
  }

  private draftOf(chat: string | undefined) {
    return chat && this.drafts.get(chat);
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
    this.update({ notice: undefined, announcement: undefined, recovered: false });
    const call = this.call ?? this.dial("recovery");
    this.unlock();
    // An answer begins once the question is silent, so it can't be the
    // question's own words, heard through the microphone.
    this.talking = { ...this.facing(), answers: identity(this.state.snapshot()) };
    this.talk.open(call.opened);
  }

  private canTalk() {
    const { chat, cutOff, command, question, doubtfulCancel, personal } = this.state.snapshot();
    const open = command ?? question;
    return !!chat && !cutOff && !deaf(personal.services) && (!open || open.aloud) && !doubtfulCancel && !this.microphoneProblem();
  }

  private facing(): Said {
    const { chat } = this.state.snapshot();
    return { chat: { id: chat!.id, title: chat!.title }, turn: chat!.working ? chat!.turn : undefined };
  }

  // startHandsFree keeps the microphone open until it is muted or ended, so
  // call it from the handler of a press.
  startHandsFree() {
    const { hands, talk, transcribing, voice, command, question } = this.state.snapshot();
    const readiness = this.ready();
    if (hands || command || question || talk !== "off" || transcribing || !this.canTalk() || readiness?.status !== "ready" || !readiness.handsFree) return;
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
    this.update({ hands: { muted: false, hearing: false }, notice: undefined, announcement: undefined, recovered: false });
    this.putTextAway();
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
    this.dropHearing();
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

  // personalise changes this conversation alone.
  personalise(change: Overrides) {
    this.personal.change(change);
  }

  resetPersonal() {
    this.personal.reset();
  }

  // allow lets this conversation's words go to the services it uses.
  allow() {
    this.personal.agree();
  }

  // disallow holds for every conversation, as allow does.
  disallow(consent: string) {
    this.personal.withdraw(consent);
  }

  goWithout() {
    this.personal.decline();
  }

  speakAnyway() {
    this.personal.speakAnyway();
  }

  lookAgain() {
    this.personal.lookAgain();
  }

  // sample says a sentence as this conversation is spoken.
  sample() {
    this.unlock();
    this.stopSpeaking();
    this.speak({ text: "This is how I sound in this conversation.", source: "announcement", wanted: true });
  }

  // readAloud says a message that is on screen, or more of it.
  readAloud(id: string, { moreDetail = false } = {}) {
    const message = this.state.snapshot().messages.find(m => m.id === id);
    if (!message) return;
    this.unlock();
    this.stopSpeaking();
    this.update({ notice: undefined });
    this.speak({ text: message.text, source: "reply", message: id, wanted: true, moreDetail });
  }

  // setAway is for as long as the page shows no sign of the microphone.
  setAway(away: boolean) {
    this.away = away;
    this.restHeld();
    this.tune();
  }

  // tune has a hands-free microphone open only while what it hears is wanted.
  // A question may come while the user is already saying the next thing: they
  // get to finish it, and to go on until they hear what is asked of what they
  // said. Then it is off, if the answer can't be given aloud. If it can, the
  // microphone is paused until the question has been heard, when it listens
  // for the answer whenever the page is silent: a "yes" in whatever it says
  // mustn't answer either.
  private tune() {
    const { hands } = this.state.snapshot();
    if (!hands) return;
    if (closed(this.state.snapshot())) {
      this.endHandsFree("closed");
      return;
    }
    const wanted = this.listens(hands);
    if (wanted === "yes" && this.talk.state === "off") this.talk.open(this.call!.opened);
    else if (wanted === "yes") this.talk.resume();
    else if (wanted === "paused") this.talk.pause();
    if (wanted !== "no" || this.talk.state === "off") return;
    this.talk.discard();
    this.dropHearing();
    if (hands.hearing) this.update({ notice: unfinished });
  }

  private listens({ muted, hearing }: NonNullable<DeskState["hands"]>): Listens {
    const { chat, command, question, doubtfulCancel, personal, speaking } = this.state.snapshot();
    if (!chat || deaf(personal.services) || this.away || muted) return "no";
    if (hearing) return "yes";
    if (doubtfulCancel) return "no";
    const open = command ?? question;
    if (!open || (!command && this.request?.asking)) return "yes";
    return open.aloud ? this.listensForAnswer(identity({ command, question }), speaking) : "no";
  }

  private listensForAnswer(id: string | undefined, speaking: boolean): Listens {
    if (this.mayStop(id)) return "yes";
    if (speaking || this.window.awaits(id)) return "paused";
    return this.window.answers(id) ? "yes" : "no";
  }

  // mayStop reports whether that question is being read out, and nothing else is,
  // in a way that the user can stop.
  private mayStop(id: string | undefined) {
    return !!this.reading?.stoppable && this.window.awaits(id) && this.reading.id === id
      && this.state.snapshot().personal.settings.sensitivity !== "off"
      && [...this.call?.playing.values() ?? []].every(({ words }) => words.question === id);
  }

  private startHearing(call: Call, utterance: number) {
    const said: Said = { ...this.facing(), recent: performance.now() - this.turnChanged < NOTICED_WITHIN_MS };
    const asked = identity(this.state.snapshot());
    // An answer is nothing more of what the user asked, and so no part of it.
    if (!this.state.snapshot().speaking && this.window.answers(asked)) {
      call.hearing = { ...said, answers: asked, page: this.aloud(), utterance };
      this.update({ hands: { ...this.state.snapshot().hands!, hearing: true }, notice: undefined, announcement: undefined });
      return;
    }
    if (!this.request?.asking && this.mayStop(asked)) {
      call.hearing = { ...said, over: asked, utterance };
      this.update({ hands: { ...this.state.snapshot().hands!, hearing: true }, notice: undefined });
      return;
    }
    this.request ??= new SpokenRequest(said.chat);
    const repeats = this.repeats.possible(this.state.snapshot().messages, this.outbox.sending);
    call.hearing = { ...said, repeats, request: this.request, held: this.held.newest, page: this.aloud(), utterance };
    this.update({ hands: { ...this.state.snapshot().hands!, hearing: true }, notice: undefined, announcement: undefined });
    this.goOn(call, call.hearing, this.request);
  }

  // goOn holds back what the page was about to send or say, as the user has
  // more to say of the same.
  private goOn(call: Call, hearing: object, request: SpokenRequest) {
    for (const [id, { words }] of call.playing) {
      if (words.request !== request) continue;
      call.playing.delete(id);
      call.session.stopPlayback(id);
      if (words.source === "announcement") continue; // it is asked anew of the whole
      request.hold(words);
      this.update({ told: this.state.snapshot().told.filter(message => message !== words.message) });
    }
    this.speaking();
    // First, as taking anything back has the page look at what is left.
    request.goesOn(hearing, []);
    request.goesOn(hearing, this.outbox.takeBack(request));
  }

  // wentOn is one utterance of a request over, with no words if there were
  // none. Once nothing more is being said, the page goes on with all of it.
  private wentOn(said: Said, words?: Utterance) {
    const { request } = said;
    if (!request) return;
    request.said(said, words);
    if (request.unfinished) return;
    const all = request.take();
    for (const [at, whole] of all.entries()) {
      const why = strayIn(whole.doubts);
      if (mayBeStop(whole.text, true)) this.waitAfterStart(request, whole, said.turn);
      else if (this.isAboutHeld(whole, !!said.repeats)) this.unlessMore(request, whole, order => this.obeyAboutHeld(order));
      else if (why === "brief") void this.nameOrHold({ ...whole, request }, said.turn);
      else if (why) this.hold({ ...whole, request }, why, said.turn);
      else if (said.repeats && isYesOrNo(whole.text)) this.holdRepeat({ ...whole, request }, said.turn);
      else if (isOnlyChoice(whole.text) && this.choosesChat()) this.hold({ ...whole, request }, "choice", said.turn);
      else if (at === all.length - 1 && mayGoOn(whole.text)) this.waitForMore(request, whole);
      else this.obey({ ...whole, request });
    }
    this.sayHeld();
  }

  // isAboutHeld reports whether words say what to do with what is held. "Send
  // it" is an answer if somebody has just asked.
  private isAboutHeld(words: Utterance, repeats: boolean) {
    const order = orderIn(words);
    return !!order && !(order.loose && (repeats || this.repeats.isAsked(this.state.snapshot().messages)));
  }

  // obeyAboutHeld acts on what the user knew of as they began to speak, and on
  // nothing that came since.
  private obeyAboutHeld({ text, held: newest }: Utterance) {
    const order = heldOrder(text)!;
    const words = this.held.find(newest!);
    if (order.do === "dismiss") this.dismissAloud(newest!, !!order.all);
    else if (!words || !this.held.has(newest!)) this.announce(alreadyGone, true);
    else if (this.switchboard.question || this.switchboard.busy) this.update({ notice: "Something else is still open. Say it again after that." });
    else this.switchboard.askHeld(words);
  }

  private dismissAloud(key: number, all: boolean) {
    const count = this.held.dismiss(key, all);
    this.heldNews.dealtWith();
    const cleared = count > 1 ? `${this.held.all.length ? "" : "All "}${count} cleared.` : "Cleared.";
    this.announce(count ? cleared : alreadyGone, true);
  }

  // aloud is what the microphone may be hearing of the page itself.
  private aloud(): Aloud[] {
    const { lastAloud } = this;
    const late = lastAloud && performance.now() - lastAloud.at < ECHOES_FOR_MS ? [lastAloud] : [];
    return [...late, ...[...this.call?.playing.values() ?? []].map(({ words }) => words)];
  }

  private fellSilent(words?: Words) {
    if (words) this.lastAloud = { ...words, at: performance.now() };
    this.times.silent(words?.turn);
  }

  // isOwnVoice reports whether an utterance is the page's own words, heard
  // through the microphone. A reply's may be the user's too, said over it, so
  // those are dropped only if they would have been held or obeyed.
  private isOwnVoice({ usual, sensitivity }: Call, words: Utterance, page: Aloud[], level?: number) {
    const echoed = page.filter(aloud => isEcho(words.text, aloud));
    if (echoed.some(({ aside }) => aside)) return true;
    if (!echoed.length || spokenOrder(words.text)) return false;
    return !!strayIn(words.doubts) || !!orderIn(words) || (level !== undefined && usual.isDistant(level, sensitivity));
  }

  // choosesChat reports whether a choice, which answers no question that is being
  // listened for, is about the chat that the user just asked to go to.
  private choosesChat() {
    return this.repeats.choosesChat(this.state.snapshot().messages, this.switchboard.busy || !!this.switchboard.question);
  }

  private stopWaiting() {
    for (const timer of this.waiting) clearTimeout(timer);
    this.waiting.clear();
  }

  // waitForMore gives the user a moment to finish a command, so that half of
  // one is neither carried out nor sent.
  private waitForMore(request: SpokenRequest, whole: Utterance) {
    this.unlessMore(request, whole, words => {
      if (parseCommand(words.text)) this.obey({ ...words, request });
      else this.update({ notice: `“${words.text}” sounded unfinished, so nothing was done. Say all of it again.` });
    });
  }

  // waitAfterStart is silent at once, in case it was "stop". If the user goes on
  // after all, "start" was the beginning of what they ask.
  private waitAfterStart(request: SpokenRequest, whole: Utterance, turn?: string) {
    this.stopSpeaking();
    this.unlessMore(request, whole, words => this.hold({ ...words, request }, "stop", turn));
  }

  private unlessMore(request: SpokenRequest, whole: Utterance, act: (words: Utterance) => void) {
    request.wait(whole);
    const timer = setTimeout(() => {
      this.waiting.delete(timer);
      const words = request.waited(whole);
      if (words) act(words);
    }, GOES_ON_WITHIN_MS);
    this.waiting.add(timer);
  }

  // hold keeps words that nobody may have meant for the agent on screen.
  private hold(words: Utterance, why: HeldFor, turn?: string, level?: number) {
    if (words.chat.id !== this.visit?.id) return; // nobody is there to miss them
    if (why === "stop") this.stopSpeaking();
    if (isNobodys(words, why)) {
      this.held.bury({ ...words, why, level, turn });
      return;
    }
    const held = this.held.add({ ...words, why, level, turn });
    this.heldNews.heard(held);
    this.lookForQuiet();
  }

  // nameOrHold is for a word too short to be sure of, as most chats' names are
  // when said alone. One that is no chat's may be a cough, so it is only held.
  private async nameOrHold(words: Utterance, turn?: string) {
    if (await this.switchboard.askIfCalled(words)) this.repeats.switched();
    else this.hold(words, "brief", turn);
  }

  // holdRepeat: whoever says it once more may well say it again.
  private holdRepeat(words: Utterance, turn?: string) {
    this.repeats.answered();
    this.hold(words, "repeated", turn);
  }

  // lookForQuiet has it said that something wasn't sent once nothing else is
  // going on.
  private lookForQuiet() {
    const { hands, speaking, transcribing, sending, seeking, command, question, doubtfulCancel, personal, voice, held } = this.state.snapshot();
    const busy = speaking || transcribing || sending || seeking || command || question || doubtfulCancel;
    this.heldNews.look(!!hands && !hands.hearing && !busy && !personal.quiet && voice === "open" && !this.away, held);
  }

  // showHeld is for as long as the page shows all that is held.
  showHeld(listing: boolean) {
    this.listing = listing;
    this.restHeld();
  }

  private restHeld() {
    this.held.rest(this.listing || this.away || document.hidden || this.state.snapshot().command?.ask.kind === "held");
  }

  // sendHeld is the user saying that they did mean them, also of what is no
  // longer held.
  sendHeld(key: number) {
    const said = this.held.find(key);
    if (said && said.chat.id !== this.visit?.id && parseCommand(said.text)) {
      this.update({ notice: `“${said.text}” is for the page itself, in “${said.chat.title}”. Go there to send it.` });
      return;
    }
    const words = this.held.take(key);
    if (!words) return;
    this.unlock();
    this.heldNews.dealtWith();
    this.switchboard.leaveHeld(key);
    this.update({ notice: undefined });
    const { chat, turn, level, why } = words;
    if (why === "distant" && level !== undefined) this.call?.usual.reset(level);
    if (this.follow({ chat, turn }, words.text, false)) return;
    // Once the user has heard something back, this isn't more of what they asked.
    const request = words.request === this.request ? words.request : undefined;
    this.obey({ ...words, request, doubts: [] }, true);
  }

  // dropHeldWords puts one away, or with all those from before it too.
  dropHeldWords(key: number, all = false) {
    this.held.dismiss(key, all);
    this.heldNews.dealtWith();
    this.switchboard.leaveHeld(key);
  }

  // strayed is why a hands-free utterance isn't the user's to act on at all. One
  // that is only brief may still be the end of a request, or an order.
  private strayed({ usual, sensitivity }: Call, { text, doubts }: Utterance, level?: number): Stray | undefined {
    if (level !== undefined && usual.isDistant(level, sensitivity)) return "distant";
    const why = strayIn(doubts);
    if (level !== undefined && !why) usual.add(level);
    if (why === "made_up") return why;
    return mayBeStop(text, false) ? "stop" : undefined;
  }

  // sayHeld says what was held back, which speak holds back again as long as
  // more of the request may go to the agent.
  private sayHeld() {
    const held = this.request?.release() ?? [];
    const answered = held.some(({ source }) => source === "reply");
    for (const words of held) this.speak({ ...words, late: words.source === "progress" && answered });
  }

  private dropHeld() {
    for (const words of this.request?.release() ?? []) this.leaveOnScreen(words);
  }

  // leaveOnScreen marks a reply that nobody will hear, and makes no more of it.
  private leaveOnScreen({ message, turn }: Words) {
    this.times.silent(turn);
    const { unspoken } = this.state.snapshot();
    if (message && !unspoken.includes(message)) this.update({ unspoken: [...unspoken, message] });
  }

  private delivered({ chat, message, submitted, request, joins }: Delivery) {
    if (submitted) this.times.submitted(message, submitted);
    if (chat !== this.visit?.id) {
      this.times.silent(message);
      return;
    }
    this.repeats.replied(message, this.state.snapshot().messages);
    const earlier = request?.prompts.slice() ?? [];
    request?.prompts.push(message);
    // The turn it joined may have ended before this was known.
    const answered = earlier.length > 0 && !this.replies.awaits(earlier);
    if (answered && joins && !this.hasTurn(message)) {
      this.times.joined(message);
      return;
    }
    this.replies.expectMore(message, earlier, joins);
    if (answered && request === this.request) this.dropHeld();
  }

  // hasTurn reports whether a prompt is known to have got a turn of its own.
  private hasTurn(prompt: string) {
    const { chat, messages } = this.state.snapshot();
    return chat?.turn === prompt || !!chat?.queued.includes(prompt) || messages.some(({ role, turn }) => role !== "user" && turn === prompt);
  }

  private requestOf(turn: string | undefined) {
    return turn !== undefined && this.request?.prompts.includes(turn) ? this.request : undefined;
  }

  // dropHearing is for an utterance that is cut off, of which nothing is sent.
  private dropHearing() {
    const hearing = this.call?.hearing;
    this.finishHearing();
    if (hearing) this.wentOn(hearing);
    if (hearing?.over) this.readAgain(hearing.over);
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
    this.putTextAway();
    const utterance = this.talk.finish();
    if (utterance === undefined) this.update({ notice: unrecorded });
    else this.call?.said.set(utterance, this.talking!);
    this.transcribing();
    this.sayUnsaid();
  }

  discard() {
    const { state } = this.talk;
    if (state === "off") return;
    this.putTextAway();
    this.talk.discard();
    // The browser's question about the microphone ends the first hold.
    this.update({ notice: state === "opening" ? unrecorded : "Discarded. Nothing was sent." });
    this.sayUnsaid();
  }

  // dropUnsaid leaves what came while the user was talking to be read.
  private dropUnsaid(drop: (words: Words) => boolean = () => true) {
    for (const words of this.unsaid) if (drop(words)) this.times.silent(words.turn);
    this.unsaid = this.unsaid.filter(words => !drop(words));
  }

  stopSpeaking() {
    this.dropUnsaid();
    this.dropHeld();
    const { session, playing } = this.call ?? {};
    for (const id of playing?.keys() ?? []) session!.stopPlayback(id);
  }

  // type keeps what is typed in place of talking, for the open chat.
  type(draft: string) {
    if (!this.visit) return;
    this.drafts.set(this.visit.id, draft);
    this.update({ draft });
  }

  sendTyped() {
    const { chat, draft = "", following } = this.state.snapshot();
    const text = draft.trim();
    if (!chat || !text || following !== "live") return;
    this.type("");
    this.update({ notice: undefined, announcement: undefined });
    this.toAgent({ chat: { id: chat.id, title: chat.title }, text, doubts: [] }, true);
  }

  // offerText has the page take what is typed, once it is known that voice
  // can't be used. It stays until the user talks again, so that it isn't
  // taken from under their fingers as voice comes and goes.
  private offerText() {
    const { voice, draft } = this.state.snapshot();
    const readiness = this.ready();
    const unusable = voice === "lost" || (voice !== "open" && readiness && readiness.status !== "ready") || deaf(this.personal.state.services);
    if (draft === undefined && (unusable || this.microphoneProblem())) this.update({ draft: "" });
  }

  // Not on a press: the button would move from under the finger, which is how
  // a hold is discarded.
  private putTextAway() {
    if (!this.state.snapshot().draft?.trim()) this.update({ draft: undefined });
  }

  // settleUnsure is the user's word that they have looked.
  settleUnsure() {
    for (const { requestId } of this.unconfirmed.left(this.visit?.id ?? "")) this.unconfirmed.remove(requestId);
    this.update({ unsure: false });
  }

  answer(key: number, text: string) {
    this.outbox.answer(key, text);
  }

  revise(key: number, text: string) {
    this.outbox.revise(key, text);
  }

  forget(key: number) {
    this.outbox.discard(key);
  }

  private update(change: Partial<DeskState>) {
    this.state.set({ ...this.state.snapshot(), ...change });
    this.lookForQuiet();
    this.namer.goOn();
  }

  private changed() {
    const { command } = this.state.snapshot();
    if (command && isChoosing(command) && !this.switchboard.question) this.repeats.switched();
    this.update({
      question: this.outbox.question, sending: this.outbox.sending,
      command: this.switchboard.question, seeking: this.switchboard.busy,
      renamed: this.switchboard.renamed,
    });
    this.restHeld();
    void this.ask();
    this.tune();
    this.sayHeld();
  }

  // ask reads a new question aloud, once.
  private async ask() {
    const { command, question, chat } = this.state.snapshot();
    const open = command ?? question;
    const id = identity({ command, question });
    // Until the chat is open its name comes first.
    if (!chat || id === this.asked) return;
    this.asked = id;
    const request = command ? undefined : this.requestAskedOf();
    if (!open?.aloud || !id) return;
    this.window.reads(id);
    const text = await askAloud(open, this.parts.ticket);
    if (this.asked !== id) return;
    // Whoever is answering has read it.
    const answering = this.talk.state !== "off" && this.talking?.answers === id;
    this.readOut(id, { text, source: "announcement", request }, { aloud: !answering && this.state.snapshot().voice === "open" });
  }

  // readOut says a question, if it is to be, and listens for its answer once
  // it has been heard. A long one is said in parts, as Slop Voice would cut it
  // short, and its end is what is asked.
  // again: it was cut short by what was no order, perhaps its own echo, so that
  // this time nothing is to cut it short.
  private readOut(id: string, words: Words, { aloud = true, again = false } = {}) {
    const parts = inParts(words.text);
    this.reading = { id, words, stoppable: aloud && !again && !likeAnOrder.test(words.text) };
    this.window.reads(id, parts.length);
    if (!aloud || !parts.every(text => this.speak({ ...words, text, question: id }))) this.window.unread(id);
    this.tune();
  }

  // requestAskedOf is what a new question is about. The user may go on with it
  // until they hear that question, if they will.
  private requestAskedOf() {
    const { request } = this;
    if (!request || !this.outbox.asks(request)) return undefined;
    const { hands, voice, personal, question } = this.state.snapshot();
    request.asking = !!question?.aloud && !!hands && voice === "open" && !personal.quiet;
    return request;
  }

  private async look(id: string, fresh: boolean) {
    const { chat } = this.state.snapshot();
    if (!fresh && chat?.id === id) return { chat, cursor: this.cursor };
    return this.chats.open(id);
  }

  private async open() {
    const { visit } = this;
    if (!visit) return;
    clearTimeout(this.reopening);
    const { id } = visit;
    const attempt = {};
    visit.attempt = attempt;
    try {
      const { chat, messages, cursor } = await this.chats.open(id);
      if (this.visit !== visit || visit.attempt !== attempt) return;
      this.cursor = cursor;
      this.update({ chat, messages, problem: undefined });
      this.tune();
      const unfollow = this.chats.follow(id, cursor, event => { if (this.visit === visit) this.followed(event); });
      const searches = this.unconfirmed.left(id).map(sending => this.search(visit, sending, messages));
      visit.unfollow = () => { for (const stop of [unfollow, ...searches]) stop(); };
      await this.arrive(visit, chat);
    } catch (error) {
      if (this.visit !== visit || visit.attempt !== attempt) return;
      const gone = error instanceof VoiceChatError && error.outcome === "refused";
      this.update({ problem: gone ? "missing" : "unreachable" });
      // A page out of sight tries again when it is shown.
      if (!gone) this.reopening = setTimeout(() => { if (!document.hidden) void this.open(); }, this.reopen.next());
    }
  }

  // search finds out whether a prompt from before the page was reloaded is in
  // its chat, however much the agent has said since. It returns what ends it.
  private search(visit: object, { chat, cursor, requestId }: Sending, recent: VoiceMessage[]): () => void {
    const holds = (messages: VoiceMessage[]) => messages.some(message => message.requestId === requestId);
    if (holds(recent)) {
      this.unconfirmed.remove(requestId);
      return () => {};
    }
    const stop = this.chats.follow(chat, cursor, event => {
      if (this.visit !== visit) return;
      if (event.kind !== "status") this.arrived(event.messages);
      else if (event.status === "live" && this.unconfirmed.left(chat).some(left => left.requestId === requestId)) this.update({ unsure: true });
      if (event.kind === "status" && event.status === "live") stop();
    });
    return stop;
  }

  // arrived settles the prompts that the chat turns out to have.
  private arrived(messages: VoiceMessage[]) {
    for (const { requestId, id } of messages) {
      if (!requestId) continue;
      this.outbox.stored(requestId, id);
      this.unconfirmed.remove(requestId);
    }
    if (this.state.snapshot().unsure && !this.unconfirmed.left(this.visit!.id).length) this.update({ unsure: false });
  }

  // arrive says which chat this is now, and then what it asks.
  private async arrive(visit: NonNullable<VoiceDesk["visit"]>, chat: ChatState) {
    if (visit.arrived) {
      const left = this.left.get(chat.id);
      const { kind, target } = chat.scope;
      const ticket = kind === "ticket" ? await this.parts.ticket(target) : undefined;
      if (this.visit !== visit) return;
      this.announce(arrival(chat, { created: visit.arrived === "created", news: left !== undefined && left !== chat.activity, ticket }));
    }
    this.asked = undefined;
    this.changed();
  }

  // announce shows the page's own words, and says them if it can.
  private announce(announcement: string, aside = false) {
    this.update({ announcement });
    if (this.state.snapshot().voice === "open") this.speak({ text: announcement, source: "announcement", aside });
  }

  private followed(event: FollowEvent) {
    if (event.kind === "status") {
      this.update({ following: event.status });
      if (event.status === "live" || event.status === "unavailable") this.inReach();
      else this.cutting ??= setTimeout(() => this.cutOff(), CUT_OFF_MS);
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
    this.arrived(messages);
    if (messages.some(({ role }) => role === "user")) this.namer.wanted(chat);
    // What is new in a history can't be told from what is old.
    if (event.kind === "update") this.hear(chat, messages);
  }

  private hear(chat: ChatState, messages: VoiceMessage[]) {
    const { progress, over } = this.replies.take(chat, messages, this.state.snapshot().following === "live");
    if (over.length) this.overtake();
    for (const { text, turn } of progress) this.speak({ text, source: "progress", late: over.length > 0, request: this.requestOf(turn) });
    for (const { reply: { id, text, turn: ended }, missed, outdone, joined } of over) {
      // The last words that it answers are what the user waited from.
      const turn = joined.at(-1) ?? ended;
      if (turn !== ended) for (const other of [ended!, ...joined.slice(0, -1)]) this.times.joined(other);
      this.times.replied(turn);
      const words: Words = { text, source: "reply", message: id, turn, request: this.requestOf(ended) };
      if (outdone) this.leaveOnScreen(words);
      else if (!missed) this.speak(words);
      else this.times.silent(turn);
      if (missed && !this.state.snapshot().personal.quiet) this.leaveUnspoken(id, "A reply came while this page was disconnected, so it wasn’t read aloud. It’s on screen.");
    }
    if (!messages.length && !over.length) return;
    clearTimeout(this.settling);
    this.settling = setTimeout(() => {
      for (const { text, turn } of this.replies.settle()) this.speak({ text, source: "progress", request: this.requestOf(turn) });
    }, SETTLED_MS);
  }

  // overtake drops the milestones that nobody has heard yet, now that there is
  // a reply. What must be heard is said all the same, before it.
  private overtake() {
    this.unsaid = this.unsaid.map(words => ({ ...words, late: true }));
    const { session, playing } = this.call ?? {};
    // The first is what is being heard, once it is prepared.
    const [sounding] = playing?.keys() ?? [];
    for (const [id, { words, milestone, prepared }] of playing ?? []) {
      const waiting = !prepared || (prepared === "milestone" && id !== sounding);
      if (!milestone || !waiting) continue;
      session!.stopPlayback(id);
      if (!prepared) this.speak({ ...words, late: true });
    }
  }

  private leaveUnspoken(message: string | undefined, notice: string) {
    const { unspoken } = this.state.snapshot();
    this.update({ notice, unspoken: message && !unspoken.includes(message) ? [...unspoken, message] : unspoken });
  }

  private stopCutting() {
    clearTimeout(this.cutting);
    this.cutting = undefined;
  }

  private inReach() {
    this.stopCutting();
    if (this.state.snapshot().cutOff) this.update({ cutOff: false, recovered: true });
  }

  // cutOff turns the microphone off while there is nobody to talk to.
  private cutOff() {
    const { hands } = this.state.snapshot();
    this.update({ cutOff: true });
    if (hands) {
      this.endHandsFree("cut_off");
      this.sound();
    } else if (this.talk.state !== "off") {
      this.discard();
      this.update({ notice: unfinished });
    }
  }

  // sound tells whoever isn't looking that nobody listens any more.
  private sound() {
    (this.call?.speaker ?? this.spare)?.play("lost", lostTone());
  }

  // speak waits for the user to finish talking. Hands-free, the player does.
  // It reports whether the words are being said now.
  private speak(words: Words): boolean {
    const { request, source } = words;
    if (request && request === this.request && source !== "announcement" && (request.unfinished || this.outbox.has(request))) request.hold(words);
    else if (this.state.snapshot().personal.quiet && !words.wanted) this.times.silent(words.turn);
    else if (this.talk.state === "off" || this.state.snapshot().hands) return this.say(words);
    else this.unsaid.push({ ...words, heldUp: true });
    return false;
  }

  private sayUnsaid() {
    for (const words of this.unsaid.splice(0)) this.say(words);
  }

  private say(words: Words): boolean {
    const { text, source, message, late, moreDetail } = words;
    if (this.state.snapshot().voice !== "open") {
      this.times.silent(words.turn);
      if (source === "reply") this.leaveUnspoken(message, unread);
      return false;
    }
    if (source !== "announcement") this.namer.giveWay();
    const { playing, session } = this.call!;
    const { voice, how } = this.personal.speech();
    const milestone = source === "progress" && !late && this.milestoneDue();
    const id = session.speak(text, voice, { ...how, source, options: { ...how.options, moreDetail }, noMilestone: source === "progress" && !milestone });
    playing.set(id, { words, milestone });
    const { told, unspoken } = this.state.snapshot();
    if (message) this.update({ told: [...told.filter(one => one !== message), message], unspoken: unspoken.filter(one => one !== message) });
    this.speaking();
    return true;
  }

  // One at a time, as each is out of date by the next.
  private milestoneDue() {
    const { progress } = this.state.snapshot().personal.settings;
    if (progress === "important" || [...this.call!.playing.values()].some(({ milestone }) => milestone)) return false;
    return progress === "all" || performance.now() - this.milestoneAt >= MILESTONE_EVERY_MS;
  }

  private prepared(playbackId: string, speechClass: SpeechClass) {
    const playing = this.call!.playing.get(playbackId);
    if (!playing) return;
    playing.prepared = speechClass;
    if (speechClass === "milestone") this.milestoneAt = performance.now();
  }

  private speaking() {
    // Until it is prepared, progress may well turn out to be nothing to say.
    const sources = [...this.call?.playing.values() ?? []].flatMap(({ words, prepared }) =>
      words.source === "progress" && (!prepared || prepared === "none") ? [] : [words.source]);
    const was = this.state.snapshot().speaking;
    this.update({ speaking: sources.length > 0, reading: sources.includes("reply") });
    if (was !== sources.length > 0) this.tune();
  }

  private dial(reason: "first" | "recovery", mode: Mode = "push_to_talk"): Call {
    this.redialer.dialled();
    const speaker = this.spare ?? this.parts.speaker();
    this.spare = undefined;
    const mine = (act: () => void) => { if (this.call === call) act(); };
    const events: SessionEvents = {
      onSpeechStarted: e => mine(() => { if (mode === "hands_free") this.startHearing(call, e.utterance); }),
      onTurnEnded: e => mine(() => this.turnEnded(call, e.utterance)),
      onTranscript: t => { if (t.final) this.heard(call, t); },
      onInputFailed: f => this.unheard(call, f),
      onSpeechPrepared: e => mine(() => {
        this.prepared(e.playbackId, e.speechClass);
        this.speaking();
      }),
      onAudible: ({ playbackId, at, waited }) => mine(() => {
        const words = call.playing.get(playbackId)?.words;
        if (words) this.answeredAloud(words);
        this.times.audible(words?.turn, at, words?.heldUp ? "user" : waited, speaker.lagMs);
      }),
      onPlaybackEnded: e => mine(() => this.played(e)),
      onEnded: end => mine(() => this.lost(end.reason !== "lost")),
    };
    const session = new VoiceSession({ mode, transport: this.parts.transport, player: speaker, ...events });
    const opened = session.start(reason).then(() => session);
    const call: Call = { session, mode, speaker, opened, said: new Map(), playing: new Map(), sensitivity: "normal", listening: untold, usual: new UsualLevel() };
    this.call = call;
    this.tell(call);
    this.update({ voice: "opening" });
    opened.then(
      () => mine(() => this.opened(reason)),
      (error: unknown) => mine(() => {
        const failure = error instanceof StreamError ? error.failure : "failed";
        this.lost(failure !== "lost");
        if (failure === "limit") this.update({ notice: full });
      }),
    );
    return call;
  }

  // answeredAloud: the user hears something back, so what they say next is
  // something new. Hearing a question, they have to answer it first.
  private answeredAloud({ request, source }: Words) {
    if (!request || request !== this.request) return;
    if (source === "announcement") request.asking = false;
    else this.request = undefined;
    this.tune();
  }

  private opened(reason: "first" | "recovery") {
    const { notice, hands, recovered } = this.state.snapshot();
    this.redialer.opened();
    const quiet = this.talk.state === "off" && !hands;
    this.update({ voice: "open", recovered: recovered || (reason === "recovery" && quiet), notice: notice === full ? undefined : notice });
    if (reason === "recovery") this.unlock();
    this.times.flush();
  }

  // lost leaves the microphone off: only a press opens it. failed: trying
  // again at once won't help.
  private lost(failed: boolean) {
    const unsaid = this.unsaid.splice(0);
    const { notice, hands } = this.state.snapshot();
    this.endHandsFree("lost");
    this.update({ notice });
    this.hush();
    this.hangUp();
    this.update({ voice: "lost", recovered: false });
    // Nobody is there to say them now, so this marks them.
    for (const words of unsaid) this.say(words);
    if (hands) this.sound();
    this.redialer.lost(failed);
    this.offerText();
  }

  // hush leaves open questions to be answered on screen alone.
  private hush() {
    this.outbox.hush();
    this.switchboard.hush();
  }

  // hangUp ends the call, but for the transcripts of what was already said.
  private hangUp() {
    const { call } = this;
    this.call = undefined;
    this.dropUnsaid();
    this.talk.discard();
    this.update({ speaking: false, reading: false });
    if (!call) return;
    for (const [id, { words }] of call.playing) {
      call.session.stopPlayback(id);
      this.times.silent(words.turn);
    }
    if (!call.said.size) this.spare = call.speaker;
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
    if (call.speaker !== this.spare) call.speaker.close().catch(() => { /* already closed */ });
  }

  private transcribing() {
    const calls = [...this.leaving, ...(this.call ? [this.call] : [])];
    this.update({ transcribing: calls.some(({ said }) => said.size > 0) });
  }

  private heard(call: Call, { utterance, text, doubts, spokenAt, speechMs, levelDb }: Parameters<NonNullable<SessionEvents["onTranscript"]>>[0]) {
    const said = call.said.get(utterance);
    if (!said) return;
    this.written(call, utterance);
    const words = text.trim();
    const prompt = { chat: said.chat, text: words, doubts, spoken: { input: call.mode === "hands_free" ? call.mode : "push_to_talk", at: spokenAt } as const, held: said.held, scrap: isScrap(call, speechMs, levelDb) };
    if (said.over) {
      this.heardOver(call, said.over, prompt, levelDb);
      return;
    }
    if (said.answers) {
      this.heardAnswer(call, said.answers, prompt, { levelDb, page: said.page ?? [] });
      return;
    }
    if (words && this.isOwnVoice(call, prompt, said.page ?? [], levelDb)) {
      this.wentOn(said);
      return;
    }
    const stray = call.mode === "hands_free" && words ? this.strayed(call, prompt, levelDb) : undefined;
    if (stray) {
      this.hold({ ...prompt, request: said.request }, stray, said.turn, levelDb);
      this.wentOn(said);
      return;
    }
    const done = this.follow(said, words, doubts.length > 0);
    if (said.request) this.wentOn(said, done ? undefined : prompt);
    else if (!done) this.obey(prompt);
  }

  // isEchoedYes: a question's last words may be a yes themselves, as in "Send
  // it?", and what a yes sends can't be taken back.
  private isEchoedYes(text: string, page: Aloud[]) {
    return parseAnswer(text)?.is === "yes" && page.some(aloud => isEcho(text, { text: aloud.text }));
  }

  private heardAnswer(call: Call, id: string, prompt: Utterance, { levelDb, page }: { levelDb?: number; page: Aloud[] }) {
    const { text, doubts } = prompt;
    if (this.isEchoedYes(text, page)) {
      this.update({ notice: notAnEchoedYes });
      return;
    }
    const handsFree = call.mode === "hands_free";
    // An open microphone takes a cough for speech now and then.
    if (handsFree && !text) return;
    const stray = handsFree ? this.strayed(call, prompt, levelDb) ?? strayIn(doubts) : undefined;
    // Most names are short, and to go to a chat that is on offer harms nothing.
    if (stray && !(stray === "brief" && this.switchboard.picks(text))) this.update({ notice: notAnAnswer[stray] });
    else this.answered(id, { text, doubts });
  }

  // heardOver takes an order to stop, said while a question was read, for a "no".
  // The question's own words may be all that was heard, so nothing else counts:
  // a yes sends what it reads out, and has to come after all of it.
  private heardOver(call: Call, id: string, prompt: Utterance, levelDb?: number) {
    const stops = spokenOrder(prompt.text) === "quiet" && this.strayed(call, prompt, levelDb) !== "distant";
    if (!stops) this.readAgain(id);
    if (identity(this.state.snapshot()) !== id) return;
    if (stops) {
      this.stopSpeaking();
      this.answered(id, { text: "No.", doubts: [] });
    } else if (prompt.text) this.update({ notice: "Only “stop” or “cancel” counts while a question is read. Answer once it has been." });
  }

  private readAgain(id: string) {
    const { hands, voice } = this.state.snapshot();
    // It may have been answered on screen, or been heard to its end.
    if (!hands || voice !== "open" || this.reading?.id !== id || identity(this.state.snapshot()) !== id) return;
    if (this.window.answers(id)) return;
    this.stopSpeaking();
    this.readOut(id, this.reading.words, { again: true });
  }

  // follow does what a whole utterance means to the page itself, if anything.
  // It reports whether there is nothing in it for the agent.
  private follow(said: Said, words: string, doubtful: boolean): boolean {
    switch (words && spokenOrder(words)) {
      case "":
        // An open microphone takes a cough for speech now and then.
        if (!this.state.snapshot().hands) this.update({ notice: "No words were heard, so nothing was sent. Try again." });
        break;
      case "cancel":
        this.cancelSpoken(said, doubtful);
        break;
      case "quiet":
        this.stopSpeaking();
        this.update({ notice: said.turn ? "The agent is still working. To stop that, say “cancel the turn” or use Cancel turn." : "Nothing was sent." });
        break;
      case "detail":
        return this.elaborate(said.chat);
      default:
        return false;
    }
    return true;
  }

  // elaborate says more of the reply last read aloud, if there was one.
  private elaborate(chat: ChatName) {
    const last = this.state.snapshot().told.at(-1);
    if (!last || chat.id !== this.visit?.id) return false;
    this.readAloud(last, { moreDetail: true });
    return true;
  }

  private written(call: Call, utterance: number) {
    const was = call.said.delete(utterance);
    this.transcribing();
    this.settle(call);
    return was;
  }

  private toAgent(words: Utterance, read: boolean) {
    this.switchboard.movedOn();
    this.outbox.add(words, read);
  }

  // obey does what the page was told, and sends the agent everything else.
  // read: the user has seen the text and asked for it to be sent.
  private obey(words: Utterance, read = false) {
    const command = parseCommand(words.text);
    const here = words.chat.id === this.visit?.id;
    if (here && (command?.do === "switch" || command?.do === "other")) this.repeats.switched();
    else this.repeats.movedOn();
    if (here && !this.held.all.length) this.heldNews.dealtWith();
    if (!command) this.toAgent(words, read);
    else if (here) this.switchboard.run(command, words);
    else this.update({ notice: `You said “${words.text}” and have moved since, so nothing was done.` });
  }

  private answered(id: string, { text, doubts }: { text: string; doubts: Doubt[] }) {
    const { command, question } = this.state.snapshot();
    if (identity({ command, question }) !== id) {
      this.update({ notice: "That was already settled, so what you said did nothing." });
      return;
    }
    const unclear = doubts.some(({ reason }) => reason === "unclear");
    const order = this.held.newest === undefined || command?.ask.kind === "held" ? undefined : heldOrder(text);
    if (order?.plain && order.do === "dismiss") {
      this.dismissAloud(this.held.newest!, !!order.all);
      return;
    }
    if (command ? this.switchboard.respond(text, unclear) : this.decide(question!, text, unclear)) {
      this.repeats.answered();
      return;
    }
    const open = (command ?? question)!;
    // There is more than one way to say which chat, so whoever isn't looking has
    // to hear each time that theirs wasn't understood.
    const again = this.unclear !== id || isChoosing(open);
    this.unclear = id;
    this.update({ notice: (text ? `That sounded like “${text}”. ` : "No words were heard. ") + hint(open) });
    if (again) this.readOut(id, { text: askAgain(open), source: "announcement" });
  }

  // decide takes an answer about something to send, if it was one.
  private decide({ key, text, why }: Question, said: string, unclear: boolean) {
    const answer = parseAnswer(said);
    if (answer?.is === "no") {
      this.outbox.discard(key);
      this.update({ notice: "Discarded. Nothing was sent." });
      return true;
    }
    if (answer?.is === "number") return why === "doubts" && this.outbox.correct(key, answer.id);
    if (answer?.is !== "yes" || unclear || !text.trim()) return false;
    this.outbox.answer(key, text);
    return true;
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
    const said = call.said.get(utterance);
    // It can fail while it is still being said.
    if (!this.written(call, utterance) && call === this.call) {
      if (this.state.snapshot().hands) this.dropHearing();
      else this.talk.discard();
    }
    if (said) this.wentOn(said);
    if (said?.over) this.readAgain(said.over);
    this.tune();
    this.lookAgain(); // the service may be down, or offered no more
    this.update({ notice: inputFailures[reason] ?? "Couldn’t write that down, so it wasn’t sent. Try again." });
  }

  private played({ playbackId, reason, failure }: { playbackId: string; reason: string; failure: string }) {
    const { playing } = this.call!;
    const words = playing.get(playbackId)?.words;
    playing.delete(playbackId);
    this.fellSilent(words);
    this.speaking();
    // Not heard, it won't be any more either.
    if (words && words.source !== "progress") this.answeredAloud(words);
    // The user talked over it, so it is dropped or read again.
    if (words?.question && reason !== "interrupted") this.window.read(words.question, this.call!.speaker.lagMs, () => this.tune());
    if (reason !== "failed") return;
    this.lookAgain();
    // The page's own words are on screen as it is.
    if (words?.source !== "reply") return;
    const { told, personal } = this.state.snapshot();
    this.update({ told: told.filter(id => id !== words.message) });
    // Whoever chose to go without doesn't need telling each time.
    if (failure !== "consent_needed" || !personal.declined || words.wanted) this.leaveUnspoken(words.message, outputFailures[failure] ?? unread);
  }
}
