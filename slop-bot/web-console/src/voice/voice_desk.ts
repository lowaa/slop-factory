import {
  Backoff, keepScreenOn, lostTone, microphoneHelp, microphoneProblem, onReturn, Redialer, StreamError, Talk, UsualLevel, VoiceSession,
  type Doubt, type Listening, type Mode, type ReadinessWatch, type Sensitivity, type SessionEvents, type SpeechClass,
} from "@slop-factory/voice";
import { deskChart, shownOf, type Effect, type Event, type Reason, type Shown, type Timer, type Visit } from "./chart/desk_chart";
import { openId } from "./chart/question_region";
import { Timers } from "./chart/timers";
import { picks } from "./command_question";
import { canStartHandsFree, canTalk, closed, isAsking, type Desk, type DeskPage, type DeskParts, type DeskState, type Speaker, type Turn } from "./desk";
import { isEcho, type Aloud } from "./echo";
import { Held, strayIn, type HeldFor, type Stray } from "./held";
import { HeldNews } from "./held_news";
import { heldOrder, orderIn } from "./held_orders";
import { Outbox, type ChatName, type Delivery, type Utterance } from "./outbox";
import { Namer } from "./namer";
import { impersonal, Personal } from "./personal";
import { isOnlyChoice, mayGoOn, parseAnswer, parseCommand } from "./phrases";
import { askAloud, isCommand, type Open } from "./questions";
import { isYesOrNo, Repeats } from "./repeats";
import { Replies } from "./replies";
import { deaf } from "./services";
import type { Overrides } from "./settings";
import { mayBeStop, spokenOrder } from "./spoken_order";
import { SpokenRequest, type Words } from "./spoken_request";
import { Store } from "./store";
import { Switchboard } from "./switchboard";
import { TurnTimes } from "./turn_times";
import { Unconfirmed, type Sending } from "./unconfirmed";
import { VoiceChatError, type ChatState, type FollowEvent, type Snapshot, type VoiceChat, type VoiceMessage } from "./voice_chat";
import { arrival } from "./wording";

export type { DeskState } from "./desk";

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
  // order to stop drops. Nothing else that it says counts. reading: which one of
  // it that was.
  over?: { id: string; reading: number };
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

const nothing: Omit<DeskState, keyof Shown> = { messages: [], held: [], unsent: [],
  unspoken: [], unsure: false, talk: "off", personal: impersonal, told: [],
  transcribing: false, sending: false, cancelling: false, named: 0, speaking: false, reading: false };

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

const unread = "Couldn’t read the reply aloud. It’s on screen.";
const full = "Slop Voice is in use as much as it allows. This page keeps trying.";

// Hands-free, what may not have been the user doesn't answer a question.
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

// VoiceDesk is a spoken conversation with one chat after another. It outlives
// the page that shows it, so that what was said and not yet sent isn't lost
// by looking elsewhere, but the microphone and the sound don't. Nor does a
// connection, but to wait for the transcript of what was said.
export class VoiceDesk implements Desk {
  readonly state: Store<DeskState>;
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
  private readonly switchboard: Switchboard;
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
  // What the page is doing, as far as the chart has it.
  private chart = deskChart.begin();
  private readonly timers = new Timers<Timer>();
  private unfollow?: () => void;
  private cursor = "";
  private readonly waiting = new Set<ReturnType<typeof setTimeout>>();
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
  private readonly repeats = new Repeats();
  // The page shows something else than the chat, such as the list of them.
  private away = false;
  // What the page said last, and when that ended, by performance.now().
  private lastAloud?: Aloud & { at: number };

  constructor(parts: DeskParts) {
    this.parts = parts;
    this.state = new Store({ ...nothing, ...shownOf(this.chart), microphone: parts.openMicrophone ? undefined : microphoneProblem() });
    this.readiness = parts.readiness;
    this.chats = parts.chat;
    this.personal = new Personal({
      store: parts.settings, transport: parts.transport, readiness: parts.readiness, now: parts.now ?? (() => new Date()),
      changed: () => this.personalised(),
    });
    this.unconfirmed = new Unconfirmed(parts.storage);
    this.redialer = new Redialer({
      readiness: parts.readiness, ready: () => this.canConnect(),
      dial: reason => this.happens({ type: "REDIAL", reason }),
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
      job: () => this.chart.at.command === "seeking" ? this.chart.context.job : undefined,
      isFree: () => this.chart.at.command === "idle",
      found: (job, problem) => this.happens({ type: "FOUND", job, problem }),
      ask: (said, ask) => this.happens({ type: "ASK", said, ask }),
      go: (chat, made) => this.happens({ type: "GO_TO", chat, made }),
      showList: () => { if (this.visit) this.page?.showList(this.visit.id); },
      renamed: chat => this.retitle(chat),
      tell: text => this.announce(text),
      send: said => {
        this.repeats.movedOn();
        this.toAgent(said, false);
      },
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

  // The connection is opened before the first press, so that a hold is listening sooner.
  enter(page: DeskPage) {
    this.page = page;
    if (this.entered) return;
    const watched = this.readiness.subscribe(() => {
      this.update({ readiness: this.personal.ready() });
      this.offerText();
    });
    const returned = onReturn(() => this.happens({ type: "RETURNED" }));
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
    return this.personal.ready()?.status === "ready" && !this.state.snapshot().microphone;
  }

  // personalised passes on how the conversation is to be heard from now on.
  private personalised() {
    const { state } = this.personal;
    const { quiet } = this.state.snapshot().personal;
    this.update({ personal: state, readiness: this.personal.ready() });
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
    this.happens({ type: "LEAVE" });
  }

  private letGoOfSpeaker() {
    this.spare?.close().catch(() => { /* already closed */ });
    this.spare = undefined;
  }

  unlock() {
    this.call?.speaker.unlock().catch(() => { /* what is said is on screen */ });
  }

  news(chat: ChatState): "waiting" | "working" | "new" | undefined {
    if (this.outbox.waits(chat.id)) return "waiting";
    if (chat.working) return "working";
    const left = this.left.get(chat.id);
    return left !== undefined && chat.id !== this.visit?.id && left !== chat.activity ? "new" : undefined;
  }

  // select moves to a chat, which is announced unless it is the first.
  select(chat: string | undefined) {
    this.happens({ type: "SELECT", chat, made: chat !== undefined && chat === this.created });
  }

  private turnTo(id: string | undefined) {
    this.stopWaiting();
    this.reopen.reset();
    const { chat, draft, notice: _notice, announcement: _announcement, doubtfulCancel: _cancel, ...rest } = this.state.snapshot();
    if (chat) this.left.set(chat.id, chat.activity);
    if (chat && id) this.before = { id: chat.id, title: chat.title };
    this.created = undefined;
    this.replies.forget();
    this.times.forget();
    this.stopSpeaking();
    this.request = undefined;
    this.held.clear();
    this.milestoneAt = -Infinity;
    this.state.set({ ...rest, chat: undefined, messages: [], held: [], unsent: this.held.unsent, told: [], unspoken: [], unsure: false,
      draft: this.draftOf(id) ?? (draft === undefined ? undefined : "") });
    this.personal.select(id);
    this.happens({ type: "TURNED" });
  }

  private draftOf(chat: string | undefined) {
    return chat && this.drafts.get(chat);
  }

  retry() {
    this.happens({ type: "RETRY" });
  }

  press() {
    const state = this.state.snapshot();
    if (state.hands || !canTalk(state)) return;
    this.stopSpeaking();
    this.update({ notice: undefined, announcement: undefined });
    this.happens({ type: "PRESS" });
    const call = this.call!;
    this.unlock();
    // An answer begins once the question is silent, so it can't be the
    // question's own words, heard through the microphone.
    this.talking = { ...this.facing(), answers: this.openId };
    this.talk.open(call.opened);
  }

  private get openId() {
    return openId(this.chart.context);
  }

  private facing(): Said {
    const { chat } = this.state.snapshot();
    return { chat: { id: chat!.id, title: chat!.title }, turn: chat!.working ? chat!.turn : undefined };
  }

  startHandsFree() {
    const state = this.state.snapshot();
    if (!canStartHandsFree(state)) return;
    this.happens({ type: "HANDS_FREE_ON" });
    this.unlock();
    const screen = keepScreenOn();
    const hidden = () => { if (document.hidden) this.endHandsFree("hidden"); };
    document.addEventListener("visibilitychange", hidden);
    this.letGo = () => {
      screen();
      document.removeEventListener("visibilitychange", hidden);
    };
    this.update({ hands: { muted: false, hearing: false }, notice: undefined, announcement: undefined });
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
    if (why !== "lost") this.happens({ type: "HANDS_FREE_OFF", stays: !!this.entered });
  }

  mute(muted: boolean) {
    const { hands } = this.state.snapshot();
    if (!hands || hands.muted === muted) return;
    this.update({ hands: { ...hands, muted }, notice: undefined });
    this.tune();
  }

  personalise(change: Overrides) {
    this.personal.change(change);
  }

  resetPersonal() {
    this.personal.reset();
  }

  allow() {
    this.personal.agree();
  }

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

  sample() {
    this.unlock();
    this.stopSpeaking();
    this.speak({ text: "This is how I sound in this conversation.", source: "announcement", wanted: true });
  }

  readAloud(id: string, { moreDetail = false } = {}) {
    const message = this.state.snapshot().messages.find(m => m.id === id);
    if (!message) return;
    this.unlock();
    this.stopSpeaking();
    this.update({ notice: undefined });
    this.speak({ text: message.text, source: "reply", message: id, wanted: true, moreDetail });
  }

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
    return open.aloud ? this.listensForAnswer(speaking) : "no";
  }

  private listensForAnswer(speaking: boolean): Listens {
    if (this.mayStop) return "yes";
    if (speaking || this.awaitsEnd) return "paused";
    return this.chart.at.question === "open" ? "yes" : "no";
  }

  // The question that is open is yet to be heard to its end.
  private get awaitsEnd() {
    const { question } = this.chart.at;
    return question === "wording" || question === "being_read" || question === "dying_away";
  }

  // mayStop reports whether the open question is being read out, and nothing else
  // is, in a way that the user can stop.
  private get mayStop() {
    const { reading } = this.chart.context;
    const { openId: id } = this;
    return !!reading?.stoppable && this.awaitsEnd && reading.id === id
      && this.state.snapshot().personal.settings.sensitivity !== "off"
      && [...this.call?.playing.values() ?? []].every(({ words }) => words.question === id);
  }

  private startHearing(call: Call, utterance: number) {
    const said: Said = { ...this.facing(), recent: performance.now() - this.turnChanged < NOTICED_WITHIN_MS };
    const asked = this.openId;
    // An answer is nothing more of what the user asked, and so no part of it.
    if (!this.state.snapshot().speaking && this.chart.at.question === "open") {
      call.hearing = { ...said, answers: asked, page: this.aloud(), utterance };
      this.update({ hands: { ...this.state.snapshot().hands!, hearing: true }, notice: undefined, announcement: undefined });
      return;
    }
    if (!this.request?.asking && this.mayStop) {
      call.hearing = { ...said, over: { id: asked!, reading: this.chart.context.reading!.nth }, utterance };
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
    else if (this.chart.at.command !== "idle") this.update({ notice: "Something else is still open. Say it again after that." });
    else this.happens({ type: "ASK", said: words, ask: { kind: "held", held: words.key } });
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
    return this.repeats.choosesChat(this.state.snapshot().messages, this.chart.at.command !== "idle");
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
    const state = this.state.snapshot();
    const { hands, speaking, transcribing, sending, seeking, personal, voice, held } = state;
    const busy = speaking || transcribing || sending || seeking || isAsking(state);
    this.heldNews.look(!!hands && !hands.hearing && !busy && !personal.quiet && voice === "open" && !this.away, held);
  }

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
    this.happens({ type: "HELD_GONE", held: key });
    this.update({ notice: undefined });
    const { chat, turn, level, why } = words;
    if (why === "distant" && level !== undefined) this.call?.usual.reset(level);
    if (this.follow({ chat, turn }, words.text, false)) return;
    // Once the user has heard something back, this isn't more of what they asked.
    const request = words.request === this.request ? words.request : undefined;
    this.obey({ ...words, request, doubts: [] }, true);
  }

  dropHeldWords(key: number, all = false) {
    this.held.dismiss(key, all);
    this.heldNews.dealtWith();
    this.happens({ type: "HELD_GONE", held: key });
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
    const readiness = this.personal.ready();
    const unusable = voice === "lost" || (voice !== "open" && readiness && readiness.status !== "ready") || deaf(this.personal.state.services);
    if (draft === undefined && (unusable || this.state.snapshot().microphone)) this.update({ draft: "" });
  }

  // Not on a press: the button would move from under the finger, which is how
  // a hold is discarded.
  private putTextAway() {
    if (!this.state.snapshot().draft?.trim()) this.update({ draft: undefined });
  }

  settleUnsure() {
    for (const { requestId } of this.unconfirmed.left(this.visit?.id ?? "")) this.unconfirmed.remove(requestId);
    this.update({ unsure: false });
  }

  answer(key: number, text: string) {
    this.outbox.answer(key, text);
  }

  acceptCommand(key: number) {
    this.unlock();
    this.happens({ type: "YES", key });
  }

  pickChat(key: number, chat: string) {
    this.unlock();
    this.happens({ type: "PICK", key, chat });
  }

  dropCommand(key: number) {
    this.happens({ type: "NO", key });
  }

  sendCommandAsMessage(key: number) {
    this.happens({ type: "AS_MESSAGE", key });
  }

  createChat() {
    this.unlock();
    this.happens({ type: "MAKE_CHAT" });
  }

  rename(chat: ChatName, title: string) {
    return this.switchboard.rename(chat, title);
  }

  unname() {
    return this.switchboard.unname();
  }

  revise(key: number, text: string) {
    this.outbox.revise(key, text);
  }

  forget(key: number) {
    this.outbox.discard(key);
  }

  // happens has the chart decide what an event comes to, and does it. That may
  // have something else happen, which is dealt with before the rest. also: what else the page is to be told in the same breath.
  private happens(event: Event, also: Partial<DeskState> = {}) {
    const { snapshot, effects } = deskChart.next(this.chart, event);
    this.chart = snapshot;
    this.publish({ ...also, ...shownOf(snapshot) });
    for (const effect of effects) this.carryOut(effect);
  }

  // oxlint-disable-next-line eslint/complexity -- one line for each effect, and nothing decided
  private carryOut(effect: Effect) {
    switch (effect.do) {
      case "call": return this.dial(effect.reason, effect.mode);
      case "hang_up": return this.hangUp();
      case "let_go_of_speaker": return this.letGoOfSpeaker();
      case "use_call": return this.opened(effect.reason);
      case "mourn_call": return this.lost(effect.failed);
      case "start_timer": return this.startTimer(effect.timer);
      case "stop_timer": return this.timers.stop(effect.timer);
      case "stop_following": return this.unfollow?.();
      case "turn_to": return this.turnTo(effect.chat);
      case "open_chat": return void this.open(effect.chat, effect.attempt);
      case "show_chat": return this.showChat(effect.opened);
      case "stop_listening": return this.stopListening();
      case "look": return this.changed();
      case "seek": return void this.switchboard.seek(effect.job, effect.work);
      case "go": return this.goTo(effect.chat, effect.made);
      case "stopped_choosing": return this.repeats.switched();
      case "answered": return this.repeats.answered();
      // It is nothing else that they asked, so what they switched to still counts.
      case "send_words": return this.toAgent(effect.said, true);
      case "send_held": return this.sendHeld(effect.key);
      case "dismiss_held": return this.dismissAloud(effect.key, effect.all);
      case "tell": return this.announce(effect.text);
      case "notice": return this.update({ notice: effect.text });
      case "put_question": return void this.put(effect.id, effect.open);
      case "read_again": return this.happens({ type: "WORDED", id: effect.id, words: effect.words, silent: false, again: true });
      case "read_question": return this.read(effect.id, effect.words, effect.parts);
      case "stop_speaking": return this.stopSpeaking();
      case "tune": return this.tune();
      case "discard_words": return this.outbox.discard(effect.key);
      case "answer_words": return this.outbox.answer(effect.key, effect.text);
      case "correct_words": return this.outbox.correct(effect.key, effect.id);
    }
  }

  private startTimer(timer: Timer) {
    if (timer === "cut_off") this.timers.start(timer, CUT_OFF_MS, () => this.happens({ type: "CUT_OFF_DUE" }));
    else if (timer === "dying_away") this.timers.start(timer, this.call!.speaker.lagMs, () => this.happens({ type: "FADED" }));
    else this.timers.start(timer, this.reopen.next(), () => this.happens({ type: "REOPEN_DUE", seen: !document.hidden }));
  }

  // What the chart has is changed by an event alone.
  private update(change: Partial<Omit<DeskState, keyof Shown>>) {
    this.publish(change);
  }

  private publish(change: Partial<DeskState>) {
    this.state.set({ ...this.state.snapshot(), ...change });
    this.lookForQuiet();
    this.namer.goOn();
  }

  // changed is for whatever may have the page ask something else. anew: it is
  // asked again, whatever was asked before.
  private changed(anew = false) {
    this.happens({ type: "ASKING", question: this.outbox.question, anew }, { sending: this.outbox.sending, renamed: this.switchboard.renamed });
    this.restHeld();
    this.tune();
    this.sayHeld();
  }

  private goTo(chat: string, made: boolean) {
    if (made) this.created = chat;
    this.page?.go(chat);
  }

  // put finds the words for a new question, if it is to be read out.
  private async put(id: string, open: Open) {
    const request = isCommand(open) ? undefined : this.requestAskedOf();
    if (!open.aloud) return;
    const text = await askAloud(open, this.parts.ticket);
    // Whoever is answering has read it.
    const answering = this.talk.state !== "off" && this.talking?.answers === id;
    this.happens({ type: "WORDED", id, words: { text, source: "announcement", request }, silent: answering || this.state.snapshot().voice !== "open" });
  }

  // read says a question. A long one is said in parts, as Slop Voice would cut it
  // short, and its end is what is asked.
  private read(id: string, words: Words, parts: string[]) {
    if (!parts.every(text => this.speak({ ...words, text, question: id }))) this.happens({ type: "NOT_SAID", id });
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

  private get visit() {
    return this.chart.context.visit;
  }

  private async open(id: string, attempt: number) {
    let opened: Snapshot;
    try {
      opened = await this.chats.open(id);
    } catch (error) {
      const gone = error instanceof VoiceChatError && error.outcome === "refused";
      this.happens({ type: gone ? "CHAT_REFUSED" : "CHAT_UNREACHABLE", attempt });
      return;
    }
    this.happens({ type: "CHAT_OPENED", attempt, opened });
  }

  private showChat({ chat, messages, cursor }: Snapshot) {
    const visit = this.visit!;
    this.cursor = cursor;
    this.update({ chat, messages });
    this.tune();
    const unfollow = this.chats.follow(visit.id, cursor, event => { if (this.visit === visit) this.followed(event); });
    const searches = this.unconfirmed.left(visit.id).map(sending => this.search(visit, sending, messages));
    this.unfollow = () => { for (const stop of [unfollow, ...searches]) stop(); };
    void this.arrive(visit, chat);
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
  private async arrive(visit: Visit, chat: ChatState) {
    if (visit.arrived) {
      const left = this.left.get(chat.id);
      const { kind, target } = chat.scope;
      const ticket = kind === "ticket" ? await this.parts.ticket(target) : undefined;
      if (this.visit !== visit) return;
      this.announce(arrival(chat, { created: visit.arrived === "created", news: left !== undefined && left !== chat.activity, ticket }));
    }
    this.changed(true);
  }

  // announce shows the page's own words, and says them if it can.
  private announce(announcement: string, aside = false) {
    this.update({ announcement });
    if (this.state.snapshot().voice === "open") this.speak({ text: announcement, source: "announcement", aside });
  }

  private followed(event: FollowEvent) {
    if (event.kind === "status") {
      this.happens({ type: "FOLLOWING", status: event.status });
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

  // stopListening turns the microphone off while there is nobody to talk to.
  private stopListening() {
    if (this.state.snapshot().hands) {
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

  private dial(reason: Reason, mode: Mode) {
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
      onEnded: end => mine(() => this.happens({ type: "LINK_LOST", failed: end.reason !== "lost" })),
    };
    const session = new VoiceSession({ mode, transport: this.parts.transport, player: speaker, ...events });
    const opened = session.start(reason).then(() => session);
    const call: Call = { session, mode, speaker, opened, said: new Map(), playing: new Map(), sensitivity: "normal", listening: untold, usual: new UsualLevel() };
    this.call = call;
    this.tell(call);
    opened.then(
      () => mine(() => this.happens({ type: "LINK_OPENED", reason, idle: this.talk.state === "off" && !this.state.snapshot().hands })),
      (error: unknown) => mine(() => {
        const failure = error instanceof StreamError ? error.failure : "failed";
        this.happens({ type: "LINK_LOST", failed: failure !== "lost" });
        if (failure === "limit") this.update({ notice: full });
      }),
    );
  }

  // answeredAloud: the user hears something back, so what they say next is
  // something new. Hearing a question, they have to answer it first.
  private answeredAloud({ request, source }: Words) {
    if (!request || request !== this.request) return;
    if (source === "announcement") request.asking = false;
    else this.request = undefined;
    this.tune();
  }

  private opened(reason: Reason) {
    this.redialer.opened();
    if (this.state.snapshot().notice === full) this.update({ notice: undefined });
    if (reason === "recovery") this.unlock();
    this.times.flush();
  }

  // lost leaves the microphone off: only a press opens it.
  private lost(failed: boolean) {
    const unsaid = this.unsaid.splice(0);
    const { notice, hands } = this.state.snapshot();
    this.endHandsFree("lost");
    this.update({ notice });
    this.hush();
    this.hangUp();
    // Nobody is there to say them now, so this marks them.
    for (const words of unsaid) this.say(words);
    if (hands) this.sound();
    this.redialer.lost(failed);
    this.offerText();
  }

  // hush leaves open questions to be answered on screen alone.
  private hush() {
    this.outbox.hush();
    this.happens({ type: "HUSH" });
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
    if (stray && !(stray === "brief" && picks(this.state.snapshot().command, text))) this.update({ notice: notAnAnswer[stray] });
    else this.answered(id, { text, doubts });
  }

  // heardOver takes an order to stop, said while a question was read, for a "no".
  // The question's own words may be all that was heard, so nothing else counts:
  // a yes sends what it reads out, and has to come after all of it.
  private heardOver(call: Call, over: NonNullable<Said["over"]>, prompt: Utterance, levelDb?: number) {
    const stops = spokenOrder(prompt.text) === "quiet" && this.strayed(call, prompt, levelDb) !== "distant";
    if (!stops) this.readAgain(over);
    if (this.openId !== over.id) return;
    if (stops) {
      this.stopSpeaking();
      this.answered(over.id, { text: "No.", doubts: [] });
    } else if (prompt.text) this.update({ notice: "Only “stop” or “cancel” counts while a question is read. Answer once it has been." });
  }

  private readAgain({ id, reading }: NonNullable<Said["over"]>) {
    const { hands, voice } = this.state.snapshot();
    if (hands && voice === "open") this.happens({ type: "TALKED_OVER", id, reading });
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
    else if (here) this.happens({ type: "RUN", command, said: words });
    else this.update({ notice: `You said “${words.text}” and have moved since, so nothing was done.` });
  }

  private answered(id: string, { text, doubts }: { text: string; doubts: Doubt[] }) {
    const { newest } = this.held;
    const order = newest === undefined || this.state.snapshot().command?.ask.kind === "held" ? undefined : heldOrder(text);
    if (this.openId === id && order?.plain && order.do === "dismiss") this.dismissAloud(newest!, !!order.all);
    else this.happens({ type: "ANSWER", id, text, unclear: doubts.some(({ reason }) => reason === "unclear") });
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
    if (words?.question && reason !== "interrupted") this.happens({ type: "HEARD_OUT", id: words.question, sounds: this.call!.speaker.lagMs > 0 });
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
