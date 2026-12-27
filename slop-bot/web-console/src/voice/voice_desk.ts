import {
  Backoff, heardTone, keepScreenOn, lostTone, microphoneHelp, microphoneProblem, onReturn, Redialer, StreamError, Talk, UsualLevel, VoiceSession,
  type Doubt, type Listening, type Mode, type ReadinessWatch, type Sensitivity, type SessionEvents,
} from "@slop-factory/voice";
import { deskChart, shownOf, type Effect, type Event, type Reason, type Shown, type Timer, type Visit } from "./chart/desk_chart";
import { listens, type Beside } from "./chart/listening";
import { unfinished, unrecorded, type Facing, type HandsFreeEnd, type Said } from "./chart/microphone_region";
import { openId } from "./chart/question_region";
import { Timers } from "./chart/timers";
import type { Standing } from "./chart/waiting_region";
import { canStartHandsFree, canTalk, closed, isAsking, type Desk, type DeskPage, type DeskParts, type DeskState, type Speaker, type Turn } from "./desk";
import { isEcho, type Aloud } from "./echo";
import { Held, strayIn, type HeldFor, type Stray } from "./held";
import { HeldNews } from "./held_news";
import { heldOrder, orderIn } from "./held_orders";
import { Outbox, type ChatName, type Delivery, type Utterance } from "./outbox";
import { Namer } from "./namer";
import { impersonal, Personal } from "./personal";
import { parseAnswer, parseCommand } from "./phrases";
import { askAloud, isCommand, type Open } from "./questions";
import { isYesOrNo, Repeats } from "./repeats";
import { Replies } from "./replies";
import { deaf, isSilent } from "./services";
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

interface Call {
  session: VoiceSession;
  mode: Mode;
  speaker: Speaker;
  opened: Promise<VoiceSession>;
  // The utterances without a transcript yet.
  readonly said: Map<number, Said>;
  // What the player has, by its own name for it, as the chart knows it.
  readonly playbacks: Map<string, number>;
  // What the session was last told, which begins with none of it.
  sensitivity: Sensitivity;
  listening: string;
  readonly usual: UsualLevel;
}

const nothing: Omit<DeskState, keyof Shown> = { messages: [], held: [], unsent: [],
  unsure: false, talk: "off", personal: impersonal, transcribing: false, sending: false, named: 0 };

const untold = JSON.stringify({ profile: "", names: [], consents: [] } satisfies Listening);

const inputFailures: Record<string, string> = {
  too_long: "That was too long to take in one go, so it wasn’t sent. Try again in shorter parts.",
  disconnected: "The connection was lost before that was written down, so it wasn’t sent. Say it again.",
  consent_needed: "That wasn’t sent, as you haven’t allowed your voice to go to the transcription service.",
  no_such_profile: "That wasn’t sent, as Slop Voice no longer offers the transcription service you chose.",
};

// A message that nothing follows for this long isn't the reply.
const SETTLED_MS = 3000;

// Shorter than this, what was said meanwhile gets through all the same.
const CUT_OFF_MS = 10_000;

// How long there is no answer until words fill the silence: the first time, and
// each time after. Making them takes some 0.3 s, so they are heard after about 2 s
// and 15 s.
const WORDS_AFTER_MS = [1700, 13_000, 60_000, 300_000];

// Hands-free, speech is noticed a little after it began.
const NOTICED_WITHIN_MS = 2000;

// What may be only the start of a command waits this long for the rest, as
// people go on within a second nearly every time a pause cuts what they say.
const GOES_ON_WITHIN_MS = 1000;

// For this long after it has said something, what is heard may still be that.
const ECHOES_FOR_MS = 1000;

const alreadyGone = "That one had already gone.";

const full = "Slop Voice is in use as much as it allows. This page keeps trying.";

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
  private readonly pauses = new Timers<SpokenRequest>();
  private unfollow?: () => void;
  private cursor = "";
  private readonly reopen = new Backoff();
  // What was typed to each chat and not sent. Only ever in memory.
  private readonly drafts = new Map<string, string>();
  // Over once it is known what became of the last turn that was to be cancelled.
  private ending?: Promise<void>;
  // When the turn that is running last changed, by performance.now().
  private turnChanged = -Infinity;
  // The chat before this one.
  private before?: ChatName;
  private created?: string;
  // How far each chat had got when the user left it.
  private readonly left = new Map<string, string>();
  private readonly repeats = new Repeats();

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
        return !(hands ? hands.hearing : talk !== "off") && !this.chart.context.playing.length && !transcribing && !sending;
      },
      named: chat => {
        this.retitle(chat);
        this.update({ named: this.state.snapshot().named + 1 });
      },
    });
    this.talk = new Talk({
      onState: talk => {
        this.update({ talk });
        if (talk !== "off") return;
        this.level.set(0);
        this.happens({ type: "MICROPHONE_OFF" });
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
    if (state.quiet && !quiet) this.happens({ type: "QUIET" });
    if (this.call) this.tell(this.call);
    this.tune();
    this.redialer.check();
    if (this.entered) this.offerText();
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
    this.endHandsFree("left");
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
    this.reopen.reset();
    const { chat, draft, notice: _notice, announcement: _announcement, ...rest } = this.state.snapshot();
    if (chat) this.left.set(chat.id, chat.activity);
    if (chat && id) this.before = { id: chat.id, title: chat.title };
    this.created = undefined;
    this.replies.forget();
    this.times.forget();
    this.stopSpeaking();
    this.happens({ type: "GONE_ELSEWHERE" });
    this.held.clear();
    this.state.set({ ...rest, chat: undefined, messages: [], held: [], unsent: this.held.unsent, unsure: false,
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
    this.happens({ type: "PRESS", facing: this.facing() });
  }

  private get openId() {
    return openId(this.chart.context);
  }

  private facing(): Facing {
    const { chat } = this.state.snapshot();
    return { chat: { id: chat!.id, title: chat!.title }, turn: chat!.working ? chat!.turn : undefined };
  }

  startHandsFree() {
    const state = this.state.snapshot();
    if (!canStartHandsFree(state)) return;
    this.putTextAway();
    this.happens({ type: "HANDS_FREE_ON" });
  }

  private beginWatch() {
    const screen = keepScreenOn();
    const hidden = () => { if (document.hidden) this.endHandsFree("hidden"); };
    document.addEventListener("visibilitychange", hidden);
    this.letGo = () => {
      screen();
      document.removeEventListener("visibilitychange", hidden);
    };
  }

  // endHandsFree is the one way out of it. It never stops the agent's work,
  // and what was said to its end is still sent.
  endHandsFree(why: HandsFreeEnd = "user") {
    this.happens({ type: "END_HANDS_FREE", why });
  }

  mute(muted: boolean) {
    this.happens({ type: "MUTE", muted });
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
    this.happens({ type: "AWAY", away });
  }

  // tune has the microphone do what the chart says of it, as it is by now.
  private tune() {
    if (!this.state.snapshot().hands) return;
    if (closed(this.state.snapshot())) {
      this.endHandsFree("closed");
      return;
    }
    const wanted = listens(this.chart, this.beside());
    if (wanted === "yes" && this.talk.state === "off") this.talk.open(this.call!.opened);
    else if (wanted === "yes") this.talk.resume();
    else if (wanted === "paused") this.talk.pause();
    if (wanted !== "no" || this.talk.state === "off") return;
    this.talk.discard();
    this.happens({ type: "CUT_SHORT" });
  }

  private beside(): Beside {
    const { chat, personal } = this.state.snapshot();
    return { chat: !!chat, deaf: !!deaf(personal.services), uninterrupted: personal.settings.sensitivity === "off" };
  }

  private startHearing(utterance: number) {
    const { messages } = this.state.snapshot();
    const facing = { ...this.facing(), recent: performance.now() - this.turnChanged < NOTICED_WITHIN_MS };
    this.happens({
      type: "SPEECH_BEGAN", utterance, facing, page: this.aloud(), held: this.held.newest, request: this.request ?? new SpokenRequest(facing.chat),
      repeats: this.repeats.possible(messages, this.outbox.sending), ...this.beside(),
    });
  }

  // The one that the user hasn't heard anything back on.
  private get request() {
    return this.chart.context.asked?.request;
  }

  private takeBack(request: SpokenRequest) {
    this.happens({ type: "UNSENT", request, words: this.outbox.takeBack(request) });
  }

  // takeUp has the chart see to what the user asked, by how things are by then.
  private takeUp({ words, said, last }: Extract<Effect, { do: "take_up" }>) {
    const { messages } = this.state.snapshot();
    const choosing = this.repeats.choosesChat(messages, this.chart.at.command !== "idle");
    this.happens({ type: "TAKEN_UP", words, said, last, asked: this.repeats.isAsked(messages), choosing });
  }

  private waitForMore(request: SpokenRequest) {
    this.pauses.start(request, GOES_ON_WITHIN_MS, () => this.happens({ type: "NO_MORE", request }));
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
    const { lastAloud, playing } = this.chart.context;
    const late = lastAloud && performance.now() - lastAloud.at < ECHOES_FOR_MS ? [lastAloud] : [];
    return [...late, ...playing.map(({ words }) => words)];
  }

  // isOwnVoice reports whether an utterance is the page's own words, heard
  // through the microphone. A reply's may be the user's too, said over it, so
  // those are dropped only if they would have been held or obeyed. Of an answer
  // only a yes matters, which the question may have ended with.
  private isOwnVoice({ usual, sensitivity }: Call, { over, answers, page = [] }: Said, words: Utterance, level?: number) {
    if (over || !words.text) return false;
    if (answers) return parseAnswer(words.text)?.is === "yes" && page.some(({ text }) => isEcho(words.text, { text }));
    const echoed = page.filter(aloud => isEcho(words.text, aloud));
    if (echoed.some(({ aside, filler }) => aside || filler)) return true;
    if (!echoed.length || spokenOrder(words.text)) return false;
    return !!strayIn(words.doubts) || !!orderIn(words) || (level !== undefined && usual.isDistant(level, sensitivity));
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

  // lookForQuiet has it said that something wasn't sent once nothing else is
  // going on.
  private lookForQuiet() {
    const state = this.state.snapshot();
    const { hands, speaking, transcribing, sending, seeking, personal, voice, held } = state;
    const busy = speaking || transcribing || sending || seeking || isAsking(state);
    this.heldNews.look(!!hands && !hands.hearing && !busy && !personal.quiet && voice === "open" && !this.chart.context.away, held);
  }

  showHeld(listing: boolean) {
    this.listing = listing;
    this.restHeld();
  }

  private restHeld() {
    this.held.rest(this.listing || this.chart.context.away || document.hidden || this.state.snapshot().command?.ask.kind === "held");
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
    this.happens({ type: "SENT_ANYWAY", said: { chat, turn }, words: { ...words, doubts: [] } });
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

  private sayHeld() {
    this.happens({ type: "SAY_HELD", unsent: this.isUnsent(this.request) });
  }

  private isUnsent(request: SpokenRequest | undefined) {
    return !!request && this.outbox.has(request);
  }

  // leaveOnScreen marks a reply that nobody will hear, and makes no more of it.
  private leaveOnScreen({ message, turn }: Words) {
    this.happens({ type: "LEFT", message, turn });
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
    if (answered && request) this.happens({ type: "ANSWERED_BEFORE", request });
    if (submitted) this.happens({ type: "REQUEST_SENT", turn: message, wanted: this.signals, talking: this.isTalking });
  }

  // signals is whether the user is to hear that they were heard.
  private get signals() {
    const { quiet, settings, services } = this.state.snapshot().personal;
    return settings.signals && !quiet && !isSilent(services);
  }

  // isTalking reports whether the user is, or what they said has no words yet.
  private get isTalking() {
    const { hands, talk, transcribing } = this.state.snapshot();
    return (hands ? hands.hearing : talk !== "off") || transcribing;
  }

  // standing is what became of a prompt, as far as the page was told.
  private standing(prompt: string): Standing {
    const { chat } = this.state.snapshot();
    if (!this.replies.awaits([prompt])) return "over";
    if (chat?.queued.includes(prompt)) return "queued";
    // Another's turn may run, after one that ended with nothing said.
    return chat?.working && chat.turn && this.replies.awaits([chat.turn]) ? "running" : "unknown";
  }

  private wordsDue() {
    const busy = this.isTalking || this.state.snapshot().sending;
    this.happens({ type: "WORDS_DUE", wanted: this.signals, busy, standing: this.standing(this.chart.context.sent!), ...this.speaks() });
  }

  // hasTurn reports whether a prompt is known to have got a turn of its own.
  private hasTurn(prompt: string) {
    const { chat, messages } = this.state.snapshot();
    return chat?.turn === prompt || !!chat?.queued.includes(prompt) || messages.some(({ role, turn }) => role !== "user" && turn === prompt);
  }

  private requestOf(turn: string | undefined) {
    return turn !== undefined && this.request?.prompts.includes(turn) ? this.request : undefined;
  }

  private dropWords(said: Said) {
    this.happens({ type: "WENT_ON", said });
    if (said.over) this.happens({ type: "TALKED_OVER", ...said.over });
  }

  private takeDown(said: Said) {
    const utterance = this.talk.finish();
    if (utterance === undefined) this.update({ notice: unrecorded });
    else this.call?.said.set(utterance, said);
    this.transcribing();
  }

  // writeDown is hands-free's takeDown.
  private writeDown(utterance: number, said: Said) {
    this.call!.said.set(utterance, said);
    this.transcribing();
  }

  async cancelTurn(turn: Turn) {
    const { ending } = this;
    this.happens({ type: "CANCEL", turn, waiting: this.waitingIn(turn.chat) });
    if (this.ending !== ending) await this.ending;
  }

  // waitingIn is how many prompts wait behind a chat's turn, as far as is shown.
  private waitingIn({ id }: ChatName) {
    const { chat } = this.state.snapshot();
    return chat?.id === id ? chat.queued.length : 0;
  }

  private async endTurn({ chat, turn }: Turn, waiting: number) {
    let outcome: "cancelled" | "over" | "unknown";
    try {
      outcome = await this.chats.cancel(chat.id, turn) === "cancelled" ? "cancelled" : "over";
    } catch {
      outcome = "unknown";
    }
    this.happens({ type: "CANCEL_OVER", chat, outcome, waiting });
  }

  keepTurn() {
    this.happens({ type: "KEEP_TURN" });
  }

  release() {
    if (!this.isHolding) return;
    this.putTextAway();
    this.happens({ type: "RELEASE" });
  }

  discard() {
    if (!this.isHolding) return;
    this.putTextAway();
    this.happens({ type: "SLIDE_OFF", opening: this.talk.state === "opening" });
  }

  private get isHolding() {
    return this.chart.at.microphone === "holding";
  }

  private released() {
    this.happens({ type: "RELEASED", ...this.speaks() });
  }

  stopSpeaking() {
    this.happens({ type: "STOP_SPEAKING" });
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
      case "start_timer": return this.startTimer(effect.timer, effect.nth);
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
      case "cancel_turn": this.ending = this.endTurn(effect.turn, effect.waiting); return undefined;
      case "stop_speaking": return this.stopSpeaking();
      case "unlock": return this.unlock();
      case "open_microphone": return this.talk.open(this.call!.opened);
      case "discard_audio": return this.talk.discard();
      case "begin_watch": return this.beginWatch();
      case "end_watch": return this.letGo!();
      case "leave_hands_free": return this.happens({ type: "HANDS_FREE_OFF", stays: effect.stays });
      case "wipe": return this.update({ notice: undefined, announcement: undefined });
      case "rest_held": return this.restHeld();
      case "take_down": return this.takeDown(effect.said);
      case "write_down": return this.writeDown(effect.utterance, effect.said);
      case "drop_words": return this.dropWords(effect.said);
      case "go_on": return this.happens({ type: "GOES_ON", request: effect.request });
      case "take_back": return this.takeBack(effect.request);
      case "went_on": return this.happens({ type: "WENT_ON", said: effect.said, words: effect.words });
      case "take_up": return this.takeUp(effect);
      case "wait_for_more": return this.waitForMore(effect.request);
      case "stop_waiting": return this.pauses.stop(effect.request);
      case "obey": return this.obey(effect.words, effect.read);
      case "hold": return this.hold(effect.words, effect.why, effect.turn, effect.level);
      case "name_or_hold": return void this.nameOrHold(effect.words, effect.turn);
      case "obey_about_held": return this.obeyAboutHeld(effect.words);
      case "cancel_spoken": return this.cancelSpoken(effect.said, effect.doubtful);
      case "read_more": return this.readAloud(effect.message, { moreDetail: true });
      case "give_answer": return this.answered(effect.id, effect);
      case "talked_over": return this.happens({ type: "TALKED_OVER", ...effect.over });
      case "say_held": return this.sayHeld();
      case "release_speech": return this.released();
      case "say": return this.say(effect);
      case "stop": return this.stop(effect.key);
      case "tone": return this.call!.speaker.cue(heardTone());
      case "say_anew": return void this.speak(effect.words);
      case "turn_silent": return this.times.silent(effect.turn);
      case "answered_aloud": return this.happens({ type: "ALOUD", words: effect.words });
      case "heard_out": return this.happens({ type: "HEARD_OUT", id: effect.id, sounds: this.call!.speaker.lagMs > 0 });
      case "look_again": return this.lookAgain();
      case "tune": return this.tune();
      case "discard_words": return this.outbox.discard(effect.key);
      case "answer_words": return this.outbox.answer(effect.key, effect.text);
      case "correct_words": return this.outbox.correct(effect.key, effect.id);
    }
  }

  private startTimer(timer: Timer, nth = 0) {
    if (timer === "cut_off") this.timers.start(timer, CUT_OFF_MS, () => this.happens({ type: "CUT_OFF_DUE" }));
    else if (timer === "dying_away") this.timers.start(timer, this.call!.speaker.lagMs, () => this.happens({ type: "FADED" }));
    else if (timer === "words") this.timers.start(timer, WORDS_AFTER_MS[Math.min(nth, WORDS_AFTER_MS.length - 1)], () => this.wordsDue());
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
    const answering = this.talk.state !== "off" && this.chart.context.pressedOver === id;
    this.happens({ type: "WORDED", id, words: { text, source: "announcement", request }, silent: answering || this.state.snapshot().voice !== "open" });
  }

  // read says a question. A long one is said in parts, as Slop Voice would cut it
  // short, and its end is what is asked.
  private read(id: string, words: Words, parts: string[]) {
    if (!parts.every(text => this.speak({ ...words, text, question: id }))) this.happens({ type: "NOT_SAID", id });
  }

  // requestAskedOf is what a new question is about.
  private requestAskedOf() {
    const { request } = this;
    if (!request || !this.outbox.asks(request)) return undefined;
    this.happens({ type: "ASKED_ABOUT", request, quiet: !!this.state.snapshot().personal.quiet });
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
    if (over.length) this.happens({ type: "OVERTAKEN" });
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
      if (missed && !this.state.snapshot().personal.quiet) {
        this.happens({ type: "LEFT", message: id, notice: "A reply came while this page was disconnected, so it wasn’t read aloud. It’s on screen." });
      }
    }
    if (!messages.length && !over.length) return;
    clearTimeout(this.settling);
    this.settling = setTimeout(() => {
      for (const { text, turn } of this.replies.settle()) this.speak({ text, source: "progress", request: this.requestOf(turn) });
    }, SETTLED_MS);
  }

  // stopListening turns the microphone off while there is nobody to talk to.
  private stopListening() {
    if (this.state.snapshot().hands) {
      this.endHandsFree("cut_off");
      this.sound();
    } else if (this.isHolding) {
      this.discard();
      this.update({ notice: unfinished });
    }
  }

  // sound tells whoever isn't looking that nobody listens any more.
  private sound() {
    (this.call?.speaker ?? this.spare)?.play("lost", lostTone());
  }

  // speak has the chart decide whether something is said, and when. It reports
  // whether it is being said now.
  private speak(words: Words): boolean {
    const { said } = this.chart.context;
    this.happens({ type: "SAY", words, quiet: !!this.state.snapshot().personal.quiet, unsent: this.isUnsent(words.request), ...this.speaks() });
    return this.chart.context.said !== said;
  }

  // speaks is what decides whether progress is said, whenever that is.
  private speaks() {
    return { progress: this.state.snapshot().personal.settings.progress, at: performance.now() };
  }

  private say({ key, words: { text, source, moreDetail }, noMilestone }: Extract<Effect, { do: "say" }>) {
    if (source !== "announcement") this.namer.giveWay();
    const { playbacks, session } = this.call!;
    const { voice, how } = this.personal.speech();
    playbacks.set(session.speak(text, voice, { ...how, source, options: { ...how.options, moreDetail }, noMilestone }), key);
  }

  private stop(key: number) {
    const { playbacks, session } = this.call ?? {};
    for (const [id, one] of playbacks ?? []) if (one === key) session!.stopPlayback(id);
  }

  private dial(reason: Reason, mode: Mode) {
    this.redialer.dialled();
    const speaker = this.spare ?? this.parts.speaker();
    this.spare = undefined;
    const mine = (act: () => void) => { if (this.call === call) act(); };
    const events: SessionEvents = {
      onSpeechStarted: e => mine(() => { if (mode === "hands_free") this.startHearing(e.utterance); }),
      onTurnEnded: e => mine(() => this.happens({ type: "SPEECH_ENDED", utterance: e.utterance })),
      onTranscript: t => { if (t.final) this.heard(call, t); },
      onInputFailed: f => this.unheard(call, f),
      onSpeechPrepared: ({ playbackId, speechClass }) => mine(() => {
        const key = call.playbacks.get(playbackId);
        if (key !== undefined) this.happens({ type: "PREPARED", key, class: speechClass, at: performance.now() });
      }),
      onAudible: ({ playbackId, at, waited }) => mine(() => {
        const key = call.playbacks.get(playbackId);
        const words = this.chart.context.playing.find(one => one.key === key)?.words;
        if (words) this.happens({ type: "ALOUD", words });
        this.times.audible(words?.turn, at, words?.heldUp ? "user" : waited, speaker.lagMs);
      }),
      onPlaybackEnded: e => mine(() => this.played(call, e)),
      onEnded: end => mine(() => this.happens({ type: "LINK_LOST", failed: end.reason !== "lost" })),
    };
    const session = new VoiceSession({ mode, transport: this.parts.transport, player: speaker, ...events });
    const opened = session.start(reason).then(() => session);
    const call: Call = { session, mode, speaker, opened, said: new Map(), playbacks: new Map(), sensitivity: "normal", listening: untold, usual: new UsualLevel() };
    this.call = call;
    this.tell(call);
    opened.then(
      () => mine(() => this.happens({ type: "LINK_OPENED", reason })),
      (error: unknown) => mine(() => {
        const failure = error instanceof StreamError ? error.failure : "failed";
        this.happens({ type: "LINK_LOST", failed: failure !== "lost" });
        if (failure === "limit") this.update({ notice: full });
      }),
    );
  }

  private opened(reason: Reason) {
    this.redialer.opened();
    if (this.state.snapshot().notice === full) this.update({ notice: undefined });
    if (reason === "recovery") this.unlock();
    this.times.flush();
  }

  // lost leaves the microphone off: only a press opens it.
  private lost(failed: boolean) {
    // Nobody is there to say it now, so this marks what waited.
    this.released();
    const { notice, hands } = this.state.snapshot();
    this.endHandsFree("lost");
    this.update({ notice });
    this.hush();
    this.hangUp();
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
    this.talk.discard();
    this.happens({ type: "HUNG_UP" });
    if (!call) return;
    for (const id of call.playbacks.keys()) call.session.stopPlayback(id);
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
    const own = this.isOwnVoice(call, said, prompt, levelDb);
    // Else nothing in it can count, nor tell how loud the user is.
    const counts = words && !own && (!said.over || spokenOrder(words) === "quiet");
    const stray = call.mode === "hands_free" && counts ? this.strayed(call, prompt, levelDb) : undefined;
    this.happens({ type: "WRITTEN", said, words: prompt, own, stray, level: levelDb });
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

  private cancelSpoken({ chat, turn, recent }: Pick<Said, "chat" | "turn" | "recent">, doubtful: boolean) {
    const why = doubtful ? "misheard" : recent ? "just_began" : undefined;
    this.happens({ type: "CANCEL_SAID", turn: turn ? { chat, turn } : undefined, why, waiting: this.waitingIn(chat) });
  }

  private unheard(call: Call, { utterance, reason }: { utterance: number; reason: string }) {
    if (utterance === 0) {
      if (call === this.call) this.endHandsFree("deaf");
      return;
    }
    const said = call.said.get(utterance);
    // It can fail while it is still being said.
    if (!this.written(call, utterance) && call === this.call) {
      if (this.state.snapshot().hands) this.happens({ type: "CUT_SHORT" });
      else this.talk.discard();
    }
    if (said) this.dropWords(said);
    this.tune();
    this.lookAgain(); // the service may be down, or offered no more
    this.update({ notice: inputFailures[reason] ?? "Couldn’t write that down, so it wasn’t sent. Try again." });
  }

  private played({ playbacks }: Call, { playbackId, reason, failure }: Parameters<NonNullable<SessionEvents["onPlaybackEnded"]>>[0]) {
    const key = playbacks.get(playbackId) ?? 0;
    playbacks.delete(playbackId);
    this.happens({ type: "PLAYED", key, reason, failure, declined: this.state.snapshot().personal.declined, at: performance.now() });
  }
}
