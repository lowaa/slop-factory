import type { Mode } from "@slop-factory/voice";
import { describe, expect, it } from "vitest";
import { describeChart } from "../../test/chart_drawing";
import { explore, pathTo, stuck, type Step } from "../../test/explore";
import { isAboutHeld, isOfList, type Ask } from "../command_question";
import type { Question, Utterance } from "../outbox";
import { parseAnswer } from "../phrases";
import { SpokenRequest, type Words } from "../spoken_request";
import type { ChatState, Snapshot as Opened } from "../voice_chat";
import { deskChart, shownOf, type Context, type DeskSnapshot, type Effect, type Event, type Timer } from "./desk_chart";
import { isCalm } from "./held_region";
import { isHandsFree } from "./listening";
import type { Said } from "./microphone_region";
import { askedId, openId } from "./question_region";

// Everything that can happen, in every state that can be reached, and what must
// always hold there.

interface World {
  call: "none" | Mode;
  timers: Timer[];
  following: boolean;
  // The attempt to open a chat that hasn't been answered.
  asked?: number;
  // What the outbox asks.
  question?: Question;
  // The question that words are looked for last, and the one being said, with how
  // many parts are left. Of others there is always "another".
  wording?: { id: string; visit: number };
  aloud?: { id: string; left: number };
  // The daemon was asked to end a turn, and hasn't answered.
  ending?: boolean;
  // What the player has.
  player: number[];
  // The utterances of each request that are being said or written down, and those
  // requests that wait for more.
  writing: SpokenRequest[];
  pausing: SpokenRequest[];
  // What is held that is cleared after a while.
  clearing: number[];
  // The page is out of sight.
  hidden: boolean;
}

type Regions = typeof deskChart.regions;
type Stepped = Step<Regions, Context, Event, Effect, World>;
type Kind = Event["type"];

const opened: Opened = { chat: undefined as never, messages: [], cursor: "" };
const chat = { id: "7", title: "Garden" };
const running = { chat, turn: "10" };
const said = { chat, text: "Open the chat for ticket 47", doubts: [] };
const doubts = [{ words: "47", reason: "critical" as const }];
const asksWhich = { chat, text: "Which chat is this?", doubts: [], joined: true };
const toTicket = { do: "switch", to: { kind: "ticket", id: "47" } } as const;
const choices = ["Kitchen", "Cellar"].map((title, i): ChatState => ({ id: String(i), title, scope: { kind: "global", target: "" } }) as ChatState);

const sending: Question = { key: 1, why: "doubts", chat, text: "Merge ticket 47", doubts, aloud: true };
const questions = [undefined, sending, { ...sending, aloud: false }];
const asks: Ask[] = [
  { kind: "confirm", command: toTicket, doubts }, { kind: "which", name: "chat", choices, more: false }, { kind: "none", target: toTicket.to },
  { kind: "which", choices, more: false, within: choices },
  { kind: "held", held: 3 }, { kind: "clear", held: 3, count: 2 }, { kind: "unconfirmed", wanted: { requestId: "r", title: "New chat", scope: { kind: "global", target: "" } } },
];
const answers = [["yes", false], ["yes", true], ["no", false], ["48", false], ["the first one", false], ["send it as a message", false], ["dismiss all", false], ["dismiss that", false], ["banana", false]] as const;
const words = { text: "Is that right?", source: "announcement" } as const;
const long = { ...words, text: "Plant the garden. ".repeat(15) };

const request = new SpokenRequest(chat);
const second = new SpokenRequest(chat);
const reply: Words = { text: "It is planted.", source: "reply", message: "20", turn: "10", request };
const toSay: Words[] = [
  { text: "I dig.", source: "progress", turn: "10", request }, { text: "I water.", source: "progress" }, reply, { ...reply, request: undefined, wanted: true },
  { ...words, request, question: "another" },
];
const MINUTE = 60_000;
type Say = Extract<Event, { type: "SAY" }>;
const say = (one: Words, how: Partial<Say> = {}): Say => ({ type: "SAY", words: one, quiet: false, unsent: false, progress: "some", at: 0, ...how });

type Due = Extract<Event, { type: "WORDS_DUE" }>;
const due = (how: Partial<Due>): Due => ({ type: "WORDS_DUE", wanted: true, busy: false, standing: "running", progress: "some", at: 0, ...how });

const endings = [
  { reason: "finished", failure: "", declined: false }, { reason: "interrupted", failure: "", declined: false }, { reason: "failed", failure: "", declined: false },
  { reason: "failed", failure: "consent_needed", declined: true }, { reason: "failed", failure: "consent_needed", declined: false },
];

// What an utterance can come to, for the page and for the agent.
const heardAs = (text: string, more: Partial<Utterance> = {}): Utterance => ({ chat, text, doubts: [], spoken: { input: "hands_free", at: 0 }, ...more });
const texts = ["", "Stop.", "Cancel the turn.", "More detail.", "Yes.", "Fix the bug."].map(text => heardAs(text));
const brief = heardAs("Kitchen.", { doubts: [{ words: "", reason: "brief" }] });
const clearsHeld = heardAs("Dismiss the held message.");
const cancelsHeld = heardAs("Cancel.", { held: 3 });
const wholes = [
  "Start.", "Yes.", "The second one.", "Switch to", "Fix the bug.",
].map(text => heardAs(text)).concat(brief, heardAs("Bye.", { doubts: [{ words: "", reason: "made_up" }] }), heardAs("Dismiss that.", { held: 3 }), heardAs("Send it.", { held: 3 }));
// What is held: two that the user is told of, of which one is a command, and three
// that they aren't, of which one isn't even shown and one is for another chat.
const holds: Omit<Extract<Event, { type: "HOLD" }>, "type">[] = [
  { words: heardAs("Kitchen."), why: "distant", level: -50, turn: "10" }, { words: heardAs("New chat."), why: "brief" },
  { words: heardAs("Start."), why: "stop" }, { words: heardAs("Then.", { scrap: true }), why: "brief" }, { words: heardAs("Kitchen.", { chat: { id: "8", title: "Cellar" } }), why: "brief" },
];
const keysOf = (some: readonly { key: number }[]) => some.map(({ key }) => key);
const heldOr = (context: Context) => [...keysOf(context.held), 99];

// Those that wait for more, each for its own reason, and one that doesn't.
const parts = [undefined, wholes[0], wholes[3], wholes[4], wholes[7]];

type Written = Extract<Event, { type: "WRITTEN" }>;
const writes = (whose: Partial<Said>, of: readonly Utterance[] = texts): Written[] =>
  of.map(one => ({ type: "WRITTEN", said: Object.assign({ chat }, whose), words: one, own: false }));
const doubted = (whose: Partial<Said>, text: string): Written[] => writes(whose, [heardAs(text)]).flatMap(one =>
  [{ own: true }, { stray: "distant" as const }, { stray: "made_up" as const }, { stray: "stop" as const }].map(how => Object.assign({}, one, how)));

// Each kind of event, in the variants that make a difference. A new kind has to
// be put here for this to compile.
const variants: { [T in Kind]: (context: Context, world: World) => Extract<Event, { type: T }>[] } = {
  PRESS: () => [{ type: "PRESS", facing: { chat } }],
  RELEASE: () => [{ type: "RELEASE" }],
  SLIDE_OFF: () => [true, false].map(opening => ({ type: "SLIDE_OFF", opening })),
  MICROPHONE_OFF: () => [{ type: "MICROPHONE_OFF" }],
  END_HANDS_FREE: () => [{ type: "END_HANDS_FREE", why: "user" }, { type: "END_HANDS_FREE", why: "hidden" }, { type: "END_HANDS_FREE", why: "left" }],
  MUTE: () => [true, false].map(muted => ({ type: "MUTE", muted })),
  AWAY: () => [[true, true], [true, false], [false, false]].map(([gone, list]) => ({ type: "AWAY", away: gone, list })),
  SPEECH_BEGAN: ({ asked }) => [false, true].map(uninterrupted =>
    ({ type: "SPEECH_BEGAN", utterance: 1, facing: { chat }, request: asked?.request ?? request, repeats: false, page: [], uninterrupted, owed: false })),
  SPEECH_ENDED: () => [1, 2].map(utterance => ({ type: "SPEECH_ENDED", utterance })),
  CUT_SHORT: () => [{ type: "CUT_SHORT" }],
  HANDS_FREE_ON: () => [{ type: "HANDS_FREE_ON" }],
  // It follows from END_HANDS_FREE.
  HANDS_FREE_OFF: () => [],
  REDIAL: () => (["first", "recovery"] as const).map(reason => ({ type: "REDIAL", reason })),
  LINK_OPENED: () => (["first", "recovery"] as const).map(reason => ({ type: "LINK_OPENED", reason })),
  LINK_LOST: () => [true, false].map(failed => ({ type: "LINK_LOST", failed })),
  LEAVE: () => [{ type: "LEAVE" }],
  SELECT: () => [undefined, "7", "8"].flatMap(one => [true, false].map(made => ({ type: "SELECT" as const, chat: one, made }))),
  RETRY: () => [{ type: "RETRY" }],
  RETURNED: () => [{ type: "RETURNED" }],
  REOPEN_DUE: () => [true, false].map(seen => ({ type: "REOPEN_DUE", seen })),
  CHAT_OPENED: ({ attempt }) => [attempt, attempt - 1].map(one => ({ type: "CHAT_OPENED", attempt: one, opened })),
  CHAT_REFUSED: ({ attempt }) => [attempt, attempt - 1].map(one => ({ type: "CHAT_REFUSED", attempt: one })),
  CHAT_UNREACHABLE: ({ attempt }) => [attempt, attempt - 1].map(one => ({ type: "CHAT_UNREACHABLE", attempt: one })),
  FOLLOWING: () => (["connecting", "live", "reconnecting", "unavailable"] as const).map(status => ({ type: "FOLLOWING", status })),
  CUT_OFF_DUE: () => [{ type: "CUT_OFF_DUE" }],
  RUN: () => [[], doubts].flatMap(all => [true, false].flatMap(looking => [
    { type: "RUN" as const, command: toTicket, said: { ...said, doubts: all }, looking }, { type: "RUN" as const, command: { do: "which" as const }, said: asksWhich, looking },
  ])),
  MAKE_CHAT: () => [{ type: "MAKE_CHAT" }],
  ASK: () => asks.map(ask => ({ type: "ASK", said: ask.kind === "which" ? { ...said, text: "Open the chat" } : said, ask })),
  GO_TO: () => [{ type: "GO_TO", chat: "8", made: true }],
  FOUND: ({ job }) => [{ type: "FOUND", job }, { type: "FOUND", job, problem: "It is busy." }, { type: "FOUND", job: job - 1, problem: "It is busy." }],
  YES: ({ keys }) => [keys, keys - 1].map(key => ({ type: "YES", key })),
  NO: ({ keys }) => [keys, keys - 1].map(key => ({ type: "NO", key })),
  AS_MESSAGE: ({ keys }) => [keys, keys - 1].map(key => ({ type: "AS_MESSAGE", key })),
  PICK: ({ keys }) => [keys, keys - 1].map(key => ({ type: "PICK", key, chat: "1" })),
  // Two at most, as each multiplies all the others.
  HOLD: ({ held }) => held.length > 1 ? [] : holds.map(one => Object.assign({ type: "HOLD" as const }, one)),
  ABOUT_HELD: context => heldOr(context).flatMap(held => ["Dismiss that.", "Dismiss all.", "Send that.", "Cancel."]
    .map(text => ({ type: "ABOUT_HELD", words: heardAs(text, { held }), unsure: text === "Cancel." }))),
  SEND_HELD: context => [...heldOr(context), ...keysOf(context.unsent)].map(key => ({ type: "SEND_HELD", key })),
  DISMISS_HELD: context => heldOr(context).flatMap(key => [[true, true], [true, false], [false, true], [false, false]].map(([every, aloud]) => ({ type: "DISMISS_HELD", key, all: every, aloud }))),
  CLEAR_DUE: (_, { clearing }) => clearing.map(key => ({ type: "CLEAR_DUE", key })),
  SHOW_HELD: (_, { hidden }) => [true, false].map(listing => ({ type: "SHOW_HELD", listing, hidden })),
  REST_HELD: () => [true, false].map(hidden => ({ type: "REST_HELD", hidden })),
  ASKED_ELSE: () => [{ type: "ASKED_ELSE" }],
  CALM: () => [{ type: "CALM" }],
  STIR: () => [{ type: "STIR" }],
  NEWS_DUE: () => [{ type: "NEWS_DUE" }],
  HUSH: () => [{ type: "HUSH" }],
  // Else it follows from what the page does.
  TURNED: () => [true, false].map(looking => ({ type: "TURNED", looking })),
  ASKING: (_, world) => [
    ...questions.map(question => ({ type: "ASKING" as const, question, anew: false })), { type: "ASKING", question: world.question, anew: true },
  ],
  WORDED: ({ attempt }, { wording }) => [{ id: "another", visit: attempt }, ...(wording ? [wording] : [])].flatMap(one => [
    { type: "WORDED" as const, ...one, words, silent: false }, { type: "WORDED" as const, ...one, words: long, silent: false }, { type: "WORDED" as const, ...one, words, silent: true },
  ]),
  NOT_SAID: (_, { aloud }) => ["another", ...(aloud ? [aloud.id] : [])].map(id => ({ type: "NOT_SAID", id })),
  HEARD_OUT: (_, { aloud }) => ["another", ...(aloud ? [aloud.id] : [])].flatMap(id => [true, false].map(sounds => ({ type: "HEARD_OUT" as const, id, sounds }))),
  FADED: () => [{ type: "FADED" }],
  TALKED_OVER: ({ reading }) => reading ? [[reading.id, reading.nth], [reading.id, reading.nth - 1], ["another", reading.nth]].map(([id, nth]) => ({ type: "TALKED_OVER", id: String(id), reading: Number(nth) })) : [],
  ANSWER: context => [...new Set([openId(context), askedId(context), "another"])].flatMap(id => id === undefined ? [] : answers.map(([text, unclear]) => ({ type: "ANSWER" as const, id, text, unclear }))),
  CANCEL_SAID: () => [{ type: "CANCEL_SAID", waiting: 0 }, { type: "CANCEL_SAID", turn: running, waiting: 0 }, { type: "CANCEL_SAID", turn: running, why: "misheard", waiting: 0 }],
  CANCEL: () => [{ type: "CANCEL", turn: running, waiting: 2, aloud: false }],
  KEEP_TURN: () => [{ type: "KEEP_TURN" }],
  CANCEL_OVER: (_, { ending }) => ending ? (["cancelled", "over", "unknown"] as const).flatMap(outcome => [true, false].map(aloud => ({ type: "CANCEL_OVER" as const, chat, outcome, waiting: 2, aloud }))) : [],
  // There are two things to say at most. When it is matters to progress alone.
  SAY: (context, { player }) => player.length + context.unsaid.length + context.heldBack.length > 1 ? [] : [
    ...[openId(context)].flatMap(question => question === undefined ? [] : [say({ ...words, question })]),
    ...toSay.flatMap(one => [say(one), say(one, { quiet: true })]),
    say(toSay[0], { unsent: true }), say(reply, { unsent: true }),
    ...toSay.filter(({ source }) => source === "progress").flatMap(one => [say(one, { at: MINUTE }), say(one, { progress: "important" }), say(one, { progress: "all" })]),
  ],
  RELEASED: () => [{ type: "RELEASED", progress: "some", at: 0 }],
  PREPARED: ({ playing }) => playing.filter(({ words: { source, filler }, prepared }) => (source === "progress" || filler) && !prepared)
    .flatMap(({ key, words: { filler } }) => (filler ? ["announcement"] as const : ["none", "milestone", "warning"] as const).map(is => ({ type: "PREPARED" as const, key, class: is, at: 0 }))),
  PLAYED: (_, { player }) => [0, ...player].flatMap(key => endings.map(ending => Object.assign({ type: "PLAYED" as const, key, at: 0 }, ending))),
  STOP_SPEAKING: () => [{ type: "STOP_SPEAKING" }],
  QUIET: () => [{ type: "QUIET" }],
  OVERTAKEN: () => [{ type: "OVERTAKEN" }],
  WRITTEN: context => [
    ...["another", openId(context) ?? "gone"].flatMap(id => writes({ answers: id }, [...texts, brief, clearsHeld]).concat(
      doubted({ answers: id }, "Yes."), writes({ over: { id, reading: 1 } }), doubted({ over: { id, reading: 1 } }, "Stop."),
    )),
    ...writes({}), ...writes({ turn: "10" }), ...writes({ chat: { id: "8", title: "Cellar" } }),
    ...writes({ request: context.asked?.request ?? request }), ...doubted({ request: context.asked?.request ?? request }, "Fix the bug."),
    ...writes({ request: context.asked?.request ?? request, ends: "nothing" }, [cancelsHeld]),
  ],
  // It is in two parts at most, and there is one other request.
  GOES_ON: ({ asked, earlier }, { writing }) => writing.length + (asked?.parts.length ?? 0) > 1 ? [] :
    [asked?.request ?? [request, second].find(one => !earlier.some(({ request: other }) => other === one))].flatMap(one => one ? [{ type: "GOES_ON", request: one }] : []),
  UNSENT: ({ asked }, { writing }) => asked?.saying && writing.length + asked.parts.length < 2 ? [{ type: "UNSENT", request: asked.request, words: [wholes[4]] }] : [],
  WENT_ON: (_, { writing }) => [{ type: "WENT_ON", said: { chat } }, ...writing.flatMap(one => parts.map(some => ({ type: "WENT_ON" as const, said: { chat, request: one }, words: some })))],
  TAKEN_UP: (_, { writing }) => [request, second].filter(one => !writing.includes(one)).flatMap(one => wholes.flatMap(whole => [[false, false], [true, false], [false, true]].flatMap(([waits, choosing]) => [true, false].map(repeats =>
    ({ type: "TAKEN_UP" as const, words: Object.assign({}, whole, { request: one }), said: { chat, request: one, repeats }, last: !repeats, asked: waits, choosing }))))),
  NO_MORE: (_, { pausing }) => pausing.map(one => ({ type: "NO_MORE", request: one })),
  SENT_ANYWAY: () => texts.flatMap(one => [request, second].map(whose => ({ type: "SENT_ANYWAY" as const, said: { chat }, words: Object.assign({}, one, { request: whose }) }))),
  ASKED_ABOUT: ({ asked }) => [asked?.request ?? request, new SpokenRequest(chat)].flatMap(one => [true, false].map(quiet => ({ type: "ASKED_ABOUT" as const, request: one, quiet }))),
  ALOUD: ({ asked }) => [asked?.request ?? request, undefined].flatMap(one => [reply, words].map(some => ({ type: "ALOUD" as const, words: Object.assign({}, some, { request: one }) }))),
  // Else it follows from what the page does.
  GONE_ELSEWHERE: () => [{ type: "GONE_ELSEWHERE" }],
  SAY_HELD: () => [true, false].map(unsent => ({ type: "SAY_HELD", unsent })),
  ANSWERED_BEFORE: ({ asked }) => [asked?.request ?? request, new SpokenRequest(chat)].map(one => ({ type: "ANSWERED_BEFORE", request: one })),
  LEFT: () => [{ type: "LEFT", message: "20", turn: "10" }, { type: "LEFT", message: "20", notice: "It’s on screen." }],
  HUNG_UP: () => [],
  REQUEST_SENT: () => [[true, false], [true, true], [false, false]].map(([wanted, talking]) => ({ type: "REQUEST_SENT", turn: "10", wanted, talking })),
  WORDS_DUE: () => [due({}), due({ standing: "queued" }), due({ standing: "unknown" }), due({ standing: "over" }), due({ busy: true }), due({ wanted: false }), due({ at: MINUTE })],
};

const isCancelling = (event: Event) => event.type === "WRITTEN" && event.words === cancelsHeld;

const kinds = Object.keys(variants) as Kind[];
const ends: Partial<Record<Kind, Timer>> = { WORDS_DUE: "words", CUT_OFF_DUE: "cut_off", REOPEN_DUE: "reopening", FADED: "dying_away", NEWS_DUE: "news" };

// heardOut is what is left to be said once one part of it was.
function heardOut(aloud: World["aloud"], id: string): World["aloud"] {
  if (aloud?.id !== id) return aloud;
  return aloud.left > 1 ? { ...aloud, left: aloud.left - 1 } : undefined;
}

// oxlint-disable-next-line eslint/complexity -- a line for each event
function begin(before: World, event: Event): World {
  const world = { ...before, timers: before.timers.filter(timer => timer !== ends[event.type]) };
  if ("attempt" in event && event.attempt === world.asked) world.asked = undefined;
  if (event.type === "ASKING") world.question = event.question;
  if (event.type === "WORDED") world.wording = world.wording?.id === event.id ? undefined : world.wording;
  if (event.type === "CANCEL_OVER") world.ending = false;
  // The page fell silent before: there is no call, or the user is answering.
  if (event.type === "WORDED" && event.silent) world.aloud = undefined;
  if (event.type === "NOT_SAID") world.aloud = world.aloud?.id === event.id ? undefined : world.aloud;
  if (event.type === "HEARD_OUT") world.aloud = heardOut(world.aloud, event.id);
  if (event.type === "PLAYED") world.player = world.player.filter(key => key !== event.key);
  if (event.type === "HUNG_UP") world.player = [];
  if (event.type === "GOES_ON") world.writing = [...world.writing, event.request];
  if (event.type === "WENT_ON") world.writing = world.writing.filter((_, at) => at !== world.writing.indexOf(event.said.request!));
  if (event.type === "NO_MORE") world.pausing = world.pausing.filter(one => one !== event.request);
  if (event.type === "CLEAR_DUE") world.clearing = world.clearing.filter(key => key !== event.key);
  if (event.type === "REST_HELD") world.hidden = event.hidden;
  return world;
}

// oxlint-disable-next-line eslint/complexity -- a line for each effect
function carryOut(world: World, effect: Effect): World {
  switch (effect.do) {
    case "call":
      if (world.call !== "none") throw new Error("a second call is made beside the first");
      return { ...world, call: effect.mode };
    case "hang_up":
    case "mourn_call": return { ...world, call: "none" };
    case "start_timer":
    case "stop_timer": {
      const others = world.timers.filter(timer => timer !== effect.timer);
      return { ...world, timers: effect.do === "start_timer" ? [...others, effect.timer] : others };
    }
    case "cancel_turn":
      if (world.ending) throw new Error("a second turn is cancelled beside the first");
      return { ...world, ending: true };
    case "stop_following": return { ...world, following: false };
    case "show_chat": return { ...world, following: true };
    case "open_chat": return { ...world, asked: effect.attempt };
    case "put_question": return effect.open.aloud ? { ...world, wording: { id: effect.id, visit: effect.visit } } : world;
    case "read_question": return { ...world, aloud: { id: effect.id, left: effect.parts.length } };
    // The page is silent before it says anything of another chat, too.
    case "stop_speaking":
    case "turn_to": return { ...world, aloud: undefined };
    case "say":
      if (world.call === "none") throw new Error("something is said without a call");
      return { ...world, player: [...world.player, effect.key] };
    case "stop":
      if (!world.player.includes(effect.key)) throw new Error("what the player hasn't got is stopped");
      return world;
    case "wait_for_more":
    case "stop_waiting": {
      const others = world.pausing.filter(one => one !== effect.request);
      return { ...world, pausing: effect.do === "wait_for_more" ? [...others, effect.request] : others };
    }
    case "start_clearing":
    case "stop_clearing": {
      const others = world.clearing.filter(key => key !== effect.key);
      return { ...world, clearing: effect.do === "start_clearing" ? [...others, effect.key] : others };
    }
    case "discard_words":
    case "answer_words":
    // It is asked about anew, as something else.
    case "correct_words": return { ...world, question: undefined };
    default: return world;
  }
}

// follows is what the desk has happen as it carries that out.
// oxlint-disable-next-line eslint/complexity -- a line for each effect
function follows(effect: Effect, { question, hidden }: World): Event[] {
  switch (effect.do) {
    case "turn_to": return [{ type: "STOP_SPEAKING" }, { type: "GONE_ELSEWHERE" }, { type: "TURNED", looking: true }];
    case "stop_speaking": return [{ type: "STOP_SPEAKING" }];
    case "hang_up": return [{ type: "MICROPHONE_OFF" }, { type: "HUNG_UP" }];
    case "mourn_call": return [{ type: "RELEASED", progress: "some", at: 0 }, { type: "END_HANDS_FREE", why: "lost" }, { type: "MICROPHONE_OFF" }, { type: "HUNG_UP" }];
    case "discard_audio":
    case "take_down": return [{ type: "MICROPHONE_OFF" }];
    case "leave_hands_free": return [{ type: "HANDS_FREE_OFF", stays: effect.stays }];
    case "release_speech": return [{ type: "RELEASED", progress: "some", at: 0 }];
    case "drop_words": return [{ type: "WENT_ON", said: effect.said }, ...(effect.said.over ? [{ type: "TALKED_OVER" as const, ...effect.said.over }] : [])];
    case "talked_over": return [{ type: "TALKED_OVER", ...effect.over }];
    case "go_on": return [{ type: "GOES_ON", request: effect.request }];
    case "take_back": return [{ type: "UNSENT", request: effect.request, words: [] }];
    case "went_on": return [{ type: "WENT_ON", said: effect.said, words: effect.words }];
    case "take_up": return [{ type: "TAKEN_UP", words: effect.words, said: effect.said, last: effect.last, asked: false, choosing: false }];
    case "say_held": return [{ type: "SAY_HELD", unsent: false }];
    case "answered_aloud": return [{ type: "ALOUD", words: effect.words }];
    // The player says so at once.
    case "stop": return [{ type: "PLAYED", key: effect.key, reason: "stopped", failure: "", declined: false, at: 0 }];
    case "say_anew": return [say(effect.words)];
    case "read_again": return [{ type: "WORDED", id: effect.id, visit: effect.visit, words: effect.words, silent: false, again: true }];
    case "look":
    case "discard_words":
    case "answer_words":
    case "correct_words": return [{ type: "ASKING", question, anew: false }, { type: "REST_HELD", hidden }];
    case "rest_held": return [{ type: "REST_HELD", hidden }];
    case "hold": return [{ type: "HOLD", words: effect.words, why: effect.why, turn: effect.turn, level: effect.level }];
    case "obey_about_held": return [{ type: "ABOUT_HELD", words: effect.words, unsure: effect.unsure }];
    case "send_held": return [{ type: "SEND_HELD", key: effect.key }];
    case "agree_to_cancel": return [{ type: "CANCEL", turn: effect.turn, waiting: 2, aloud: true }];
    case "keep_turn": return [{ type: "KEEP_TURN" }];
    case "dismiss_held": return [{ type: "DISMISS_HELD", key: effect.key, all: effect.all, aloud: true }];
    case "ask": return [{ type: "ASK", said: effect.said, ask: effect.ask }];
    case "send_anyway": return [{ type: "SENT_ANYWAY", said: effect.said, words: effect.words }];
    default: return [];
  }
}

const isBeingRead = ({ at: { question } }: DeskSnapshot) => question === "being_read" || question === "dying_away";

// known tells the questions apart. One about a command is never asked again once
// it is over, whichever it was, but one about words is when the user is back.
function known({ command }: Context, id: string | undefined) {
  if (id && id === openId({ command })) return "open";
  return id?.startsWith("command") ? undefined : id;
}

const told = ({ source, wanted, late, filler, request: of }: Words) => [source, wanted, late, filler, !!of];

// spoken tells apart what is said, waits or was: which it is by its number doesn't
// matter, nor what was said last.
function spoken({ playing, unsaid, heldBack, told: heard, unspoken, milestoneAt }: Context, player: number[]) {
  return [playing.map(one => [told(one.words), one.milestone, one.prepared]), unsaid.map(told), heldBack.map(told), heard, unspoken, milestoneAt === 0, player.length];
}

// requested tells apart how far a request is, but not which one it is.
const requested = ({ asked, earlier }: Context) => [asked, ...earlier].map(one => one && [one.saying, one.parts.map(({ text }) => text), one.rest?.why, one.asking]);

// holding tells apart what is held by what it says, not by which it is.
function holding({ held, unsent, news, listing, resting, command, visit }: Context, { clearing, hidden }: World) {
  const isAbout = command?.ask.kind === "held" ? command.ask.held : undefined;
  return [
    held.map(({ key, text, why }) => [text, why, news.includes(key), clearing.includes(key), key === isAbout]),
    unsent.length > 0, new Set(unsent.filter(({ chat: { id } }) => id !== visit?.id).map(({ text }) => text.startsWith("New"))).size,
    unsent.some(({ text, chat: { id } }) => id !== visit?.id && text.startsWith("New")), listing, resting, hidden,
  ];
}

// The page offers the one only while the other isn't on.
function isOffered(microphone: DeskSnapshot["at"]["microphone"], { type }: Event) {
  if (type === "HANDS_FREE_ON") return microphone === "idle";
  // Hands-free is over first, whoever leaves.
  return (type !== "PRESS" && type !== "LEAVE") || microphone === "idle" || microphone === "holding";
}

// but: what is left out all the same.
const exploreAll = (types: Kind[], but: (event: Event, world: World) => boolean = () => false) => explore<Regions, Context, Event, Effect, World>({
  chart: deskChart,
  world: { call: "none", timers: [], following: false, player: [], writing: [], pausing: [], clearing: [], hidden: false },
  // A timer that doesn't run can't go off, and what was asked for is answered once.
  events: ({ at, context }, world) => types.flatMap((type): Event[] => variants[type](context, world)).filter(event => {
    const timer = ends[event.type];
    // The page looks at that whenever something changes.
    if ((event.type === "CALM" || event.type === "NEWS_DUE") && !isCalm({ at, context }, { busy: false, quiet: false })) return false;
    if (but(event, world) || !isOffered(at.microphone, event)) return false;
    return timer ? world.timers.includes(timer) : !("attempt" in event) || event.attempt !== context.attempt || world.asked === context.attempt;
  }),
  begin, carryOut, follows,
  // How often a chat was asked for doesn't matter, but whether an answer is due.
  // Nor does it which chat it is.
  // oxlint-disable-next-line eslint/complexity -- a line for each region
  key: ({ at, context }, world) => {
    const { attempt, visit, following, recovered, command, question, put, unclear, reading, muted, away, begun, pressedOver } = context;
    const { asked, wording, aloud, question: _question, player, writing: _writing, pausing: _pausing, clearing: _clearing, hidden: _hidden, ...rest } = world;
    const { sent, nth, untold } = context;
    return {
      at, visit: visit && (types.includes("ASKING") || visit), following, recovered, rest, due: asked === attempt, late: asked !== undefined && asked !== attempt,
      command: command && [command.ask.kind, command.aloud, isOfList(command)], question,
      put: known(context, put), unclear: known(context, unclear), wording: wording?.id === put && wording?.visit === attempt, worded: !!wording && wording.id === put && wording.visit !== attempt, aloud: aloud?.id === reading?.id,
      doubtful: !!context.doubtfulCancel, reading: [known(context, reading?.id), at.question === "being_read" && reading?.left],
      speech: spoken(context, player), asks: [...context.playing.map(one => one.words), ...context.unsaid].map(one => known(context, one.question)), asking: context.asked?.asking, requests: types.includes("WENT_ON") && requested(context),
      held: types.includes("HOLD") && holding(context, world),
      undone: types.includes("RUN") && types.includes("ASKING") && [context.sought?.text, context.undone.map(({ words: { text }, moved }) => [text, moved])],
      // Which of the later words they are makes no difference.
      waiting: [!!sent, Math.min(nth, 2), !!untold],
      microphone: [muted, away, begun && [begun.utterance, known(context, begun.said.answers), known(context, begun.said.over?.id), begun.said.over?.reading === reading?.nth, !!begun.said.request], known(context, pressedOver)],
    };
  },
});

// What goes on side by side multiplies, so each part has all of its own events
// happen, and of the others' those that it depends on. A question depends on the
// chat by whether one is open, and on a command by whether that is asked about
// aloud, and is a choice. A command depends on no question, ending a turn on
// nothing but the chat, and what is said on the call and the button. What the
// microphone hears depends on the question.
const ofCommands: Kind[] = ["RUN", "MAKE_CHAT", "GO_TO", "FOUND", "YES", "NO", "AS_MESSAGE", "PICK"];
const ofQuestions: Kind[] = ["ASKING", "WORDED", "NOT_SAID", "HEARD_OUT", "FADED"];
const ofTurns: Kind[] = ["CANCEL_SAID", "CANCEL", "KEEP_TURN", "CANCEL_OVER"];
const ofSpeech: Kind[] = ["SAY", "RELEASED", "PREPARED", "PLAYED", "STOP_SPEAKING", "QUIET", "OVERTAKEN", "SAY_HELD", "ANSWERED_BEFORE", "LEFT", "HUNG_UP", "TURNED"];
const ofWaiting: Kind[] = ["REQUEST_SENT", "WORDS_DUE"];
const ofMicrophone: Kind[] = ["RELEASE", "SLIDE_OFF", "MICROPHONE_OFF", "MUTE", "AWAY", "SPEECH_BEGAN", "SPEECH_ENDED", "CUT_SHORT"];
const ofRequests: Kind[] = ["TALKED_OVER", "WRITTEN", "GOES_ON", "UNSENT", "WENT_ON", "TAKEN_UP", "NO_MORE", "SENT_ANYWAY", "ASKED_ABOUT", "ALOUD", "GONE_ELSEWHERE"];
const ofHeld: Kind[] = ["HOLD", "ABOUT_HELD", "SEND_HELD", "DISMISS_HELD", "CLEAR_DUE", "SHOW_HELD", "REST_HELD", "ASKED_ELSE", "CALM", "STIR", "NEWS_DUE"];
const ofBoth: Kind[] = ["ASK", "HUSH", "ANSWER"];
const reach = exploreAll(kinds.filter(kind => ![...ofCommands, ...ofQuestions, ...ofTurns, ...ofSpeech, ...ofMicrophone, ...ofRequests, ...ofWaiting, ...ofHeld, ...ofBoth].includes(kind)));
const commands = exploreAll([...ofCommands, ...ofBoth, "SELECT", "CHAT_OPENED"], event => event.type === "ASK" && isOfList(event));
// What a command takes the place of is told of here or in the next chat.
const givingUp = exploreAll(["RUN", "GO_TO", "FOUND", "ASK", "SELECT", "CHAT_OPENED", "ASKING"], event => (event.type === "ASKING" && !!event.question) || (event.type === "SELECT" && event.chat === undefined) ||
  (event.type === "SELECT" && event.made) || (event.type === "ASK" && event.ask.kind !== "which" && event.ask.kind !== "held" && event.ask.kind !== "clear") || (event.type === "ASK" && isOfList(event)) || ("attempt" in event && event.attempt === 0));
const asking = exploreAll([...ofQuestions, ...ofBoth, "NO", "SELECT", "LEAVE", "CHAT_OPENED"], event => event.type === "ASK" && (event.ask.kind !== "which" || isOfList(event)));
const turns = exploreAll([...ofTurns, "ANSWER", "HUSH", "SELECT", "LEAVE", "CHAT_OPENED"]);
const speech = exploreAll([...ofSpeech, "PRESS", "RELEASE", "MICROPHONE_OFF", "LINK_OPENED", "LINK_LOST"], event =>
  (event.type === "LINK_OPENED" && event.reason === "recovery") || (event.type === "LINK_LOST" && event.failed));
// What is said of a request that the user goes on with.
const resuming = exploreAll(["GOES_ON", "WENT_ON", "SAY", "PREPARED", "PLAYED", "SAY_HELD", "ANSWERED_BEFORE", "STOP_SPEAKING", "LINK_OPENED", "HANDS_FREE_ON"], (event, world) =>
  (event.type === "LINK_OPENED" && event.reason === "recovery") || (event.type === "GOES_ON" && !!world.writing.length) || (event.type === "WENT_ON" && !!event.words) ||
  (event.type === "SAY" && (event.quiet || !!event.words.wanted || event.at > 0 || event.progress !== "some")) || (event.type === "PLAYED" && event.reason !== "finished"));
const listening = exploreAll([...ofMicrophone, "PRESS", "HANDS_FREE_ON", "END_HANDS_FREE", "LINK_LOST", "ASKING", "WORDED", "HEARD_OUT", "FADED", "TALKED_OVER", "LINK_OPENED", "SELECT", "CHAT_OPENED"], event =>
  (event.type === "SELECT" && event.chat !== "7") || (event.type === "ASKING" && event.anew) || (event.type === "LINK_OPENED" && event.reason === "recovery") || (event.type === "LINK_LOST" && event.failed) ||
  (event.type === "WORDED" && (event.id === "another" || event.words.text === long.text)));
const requests = exploreAll(["GOES_ON", "UNSENT", "WENT_ON", "TAKEN_UP", "NO_MORE", "ALOUD", "GONE_ELSEWHERE"]);
// Whose an utterance is depends on nothing that went before but the question.
// oxlint-disable-next-line eslint/complexity -- one for each kind of event
const writing = exploreAll(["WRITTEN", "SENT_ANYWAY", "GOES_ON", "WENT_ON", "ASKED_ABOUT", "ASKING", "HANDS_FREE_ON", "LINK_OPENED", "SAY", "SELECT", "CHAT_OPENED"], (event, world) =>
  isCancelling(event) || (event.type === "SELECT" && event.chat !== "7") || (event.type === "ASKING" && (event.anew || event.question?.aloud === false)) || (event.type === "LINK_OPENED" && event.reason === "recovery") ||
  (event.type === "WENT_ON" && !!event.words && event.words.text !== "Switch to") ||
  (event.type === "SAY" && (event.words !== reply || event.quiet || !!world.player.length)) || (event.type === "GOES_ON" && !!world.writing.length));
// Filling a silence depends on all of it, a little, which is too much to go
// through at once: once with what the page is doing beside it, once with what is
// being said, and once with the button.
const isPlain = (event: Event) => (event.type !== "LINK_OPENED" || event.reason === "first") && (event.type !== "LINK_LOST" || !event.failed) &&
  (event.type !== "SELECT" || (!event.made && event.chat !== undefined)) && (event.type !== "PLAYED" || event.failure === "");
// Enough of what is said, and of the call, to be in the way of words or not.
const isSaid = (event: Event) => event.type !== "SAY" ||
  (event.at === 0 && !event.quiet && event.progress === "some" && (event.words === toSay[1] || event.words === reply));
const isOpen = (event: Event) => (event.type !== "SELECT" || event.chat === "7") && (event.type !== "FOLLOWING" || event.status === "live") &&
  (!("attempt" in event) || event.attempt !== 0);
const isHeard = (event: Event) => (event.type !== "PLAYED" || event.reason !== "failed") && (event.type !== "PREPARED" || event.class !== "warning");
// A question that is said, or waits to be, beside a reply.
const reading = exploreAll(["SAY", "ASKING", "ASK", "NO", "PRESS", "RELEASE", "PLAYED", "LINK_OPENED", "SELECT", "CHAT_OPENED"], event => !isPlain(event) || !isOpen(event) ||
  (event.type === "SAY" && event.words !== reply && (!event.words.question || event.words.question === "another")) || (event.type === "ASK" && event.ask.kind !== "which") || (event.type === "PLAYED" && event.reason !== "finished"));
const besides = exploreAll([...ofWaiting, "GOES_ON", "PLAYED", "STOP_SPEAKING", "HANDS_FREE_ON", "LINK_OPENED", "LINK_LOST", "SELECT", "CHAT_OPENED", "FOLLOWING", "ASKING", "CANCEL", "CANCEL_OVER"],
  // What became of a turn is said, so there would be ever more of it.
  (event, world) => !isPlain(event) || (event.type === "CANCEL" && !!world.player.length) || (event.type === "GOES_ON" && !!world.writing.length) || (event.type === "FOLLOWING" && event.status === "unavailable") || (event.type === "ASKING" && (event.anew || !!event.question?.aloud)));
const speaking = exploreAll([...ofWaiting, "SAY", "PREPARED", "PLAYED", "STOP_SPEAKING", "QUIET", "OVERTAKEN", "HANDS_FREE_ON", "LINK_OPENED", "SELECT", "CHAT_OPENED", "FOLLOWING"],
  event => ![isPlain, isSaid, isOpen, isHeard].every(is => is(event)));
const pressing = exploreAll([...ofWaiting, "PRESS", "RELEASE", "LINK_OPENED", "LINK_LOST", "SELECT", "CHAT_OPENED"], event => ![isPlain, isOpen].every(is => is(event)));
const filling = { ...speaking, places: [besides, speaking, pressing].flatMap(({ places }) => places), steps: [besides, speaking, pressing].flatMap(({ steps }) => steps) };
// What became of a turn is said, and another may be in doubt by then.
const cancelled = exploreAll(["CANCEL_SAID", "CANCEL_OVER", "HANDS_FREE_ON", "LINK_OPENED", "SELECT", "CHAT_OPENED"], (event, world) => !isPlain(event) || !isOpen(event) || (event.type === "CANCEL_SAID" && !event.why && !!world.player.length));
// What is asked waits while ending a turn is asked about.
// oxlint-disable-next-line eslint/complexity -- one for each kind of event
const together = exploreAll([...ofTurns, ...ofQuestions, "ASK", "ANSWER", "SELECT", "CHAT_OPENED"], event => !isPlain(event) || !isOpen(event) ||
  (event.type === "ASK" && event.ask.kind !== "which") || (event.type === "WORDED" && (event.id === "another" || event.words.text === long.text)) ||
  (event.type === "ANSWER" && (event.id === "another" || event.unclear)) || (event.type === "CANCEL_OVER" && event.outcome !== "cancelled") || event.type === "NOT_SAID");
// What is held depends on whether there is a call, on the chat, and on what is
// asked about it. What keeps it from being cleared is a part of its own.
const keeping = exploreAll([...ofHeld.filter(kind => kind !== "REST_HELD"), "YES", "NO", "HANDS_FREE_ON", "LINK_OPENED", "SELECT"], event => !isPlain(event) || (event.type === "SHOW_HELD" && event.listing));
const looking = exploreAll(["HOLD", "ABOUT_HELD", "SEND_HELD", "DISMISS_HELD", "CLEAR_DUE", "SHOW_HELD", "REST_HELD", "AWAY", "YES", "NO", "SELECT"], event =>
  !isPlain(event) || !isOpen(event) || (event.type === "HOLD" && event.why !== "distant" && event.why !== "stop"));
const answering = exploreAll(["HOLD", "WRITTEN", "GOES_ON", "WENT_ON", "ASKING", "SELECT"], (event, world) => !isPlain(event) || !isOpen(event) || (event.type === "WRITTEN" && event.words !== clearsHeld) ||
  (event.type === "HOLD" && event.why !== "distant") || (event.type === "GOES_ON" && !!world.writing.length) || (event.type === "ASKING" && event.anew));
// What is asked over the list depends on the list, and on the microphone.
const choosing = exploreAll(["ASK", "NO", "AWAY", "ANSWER", "HANDS_FREE_ON", "END_HANDS_FREE", "LINK_OPENED", "LINK_LOST", "SELECT", "CHAT_OPENED"], (event, world) =>
  !isPlain(event) || !isOpen(event) || (event.type === "ASK" && (world.call !== "hands_free" || !(isOfList(event) || event.ask.kind === "none"))));
// "Cancel" waits for more as any order does, so what comes after it isn't followed.
const cancelling = exploreAll(["WRITTEN", "GOES_ON", "WENT_ON", "SELECT"], (event, { writing: some }) => !isPlain(event) || !isOpen(event) ||
  (event.type === "WRITTEN" && !isCancelling(event)) || (event.type === "GOES_ON" && !!some.length) || (event.type === "WENT_ON" && !!event.words && event.words.text !== "Switch to"));
const all = [cancelling, reach, commands, givingUp, asking, choosing, turns, together, cancelled, speech, listening, requests, writing, resuming, reading, besides, speaking, pressing, keeping, looking, answering];

const isJoined = ({ at }: DeskSnapshot) => ["joining", "live", "shaky", "cut_off", "gone"].includes(at.chat);
const story = (place: Stepped["from"]) => pathTo(place).map(event => JSON.stringify(event));

// always holds in every place, or is told with what led to where it doesn't.
function always(rule: (snapshot: DeskSnapshot, world: World) => boolean, { places } = asking) {
  const broken = places.find(({ snapshot, world }) => !rule(snapshot, world));
  expect(broken && story(broken)).toBeUndefined();
}

// whenever one of the effects is to be carried out, that holds of what led to it.
function whenever(which: (effect: Effect) => boolean, rule: (step: Stepped) => boolean, steps = [...commands.steps, ...asking.steps]) {
  const those = steps.filter(({ effects }) => effects.some(which));
  expect(those.length).toBeGreaterThan(0);
  const broken = those.find(step => !rule(step));
  expect(broken && [...story(broken.from), JSON.stringify(broken.event)]).toBeUndefined();
}

const isFiller = (effect: Effect) => effect.do === "say" && !!effect.words.filler;
const isMilestone = (effect: Effect) => effect.do === "say" && effect.words.source === "progress" && !effect.noMilestone;

// How many words answer a turn, and how many of those are being said, or wait.
const count = (some: readonly Words[]) => some.filter(({ turn }) => turn).length;
const inHand = ({ context: { playing, unsaid, heldBack } }: DeskSnapshot) => count([...playing.map(one => one.words), ...unsaid, ...heldBack]);

const ofRequest = ({ asked, earlier }: Context) => [...(asked ? [asked] : []), ...earlier];
const besidesQuestions = ({ playing, unsaid }: Context) => [...playing.map(one => one.words), ...unsaid].filter(({ question }) => !question);
const unsaidOf = (context: Context) => ofRequest(context).flatMap(({ parts: some, rest }) => rest ? some.concat(rest.words) : some);
const dealtWith = new Set<Effect["do"]>(["obey", "hold", "name_or_hold", "obey_about_held"]);
const lengthOf = (some: readonly Utterance[]) => some.map(({ text }) => text).join(" ").split(/\s+/).filter(Boolean).length;

// What an utterance is taken for as it begins.
const kindOf = ({ after: { context: { begun } } }: Stepped) => begun?.said.answers ? "answers" : begun?.said.over ? "over" : "request";

describe("in every state that can be reached", () => {
  it("has every move come up", () => {
    expect(reach.untaken.filter(move => all.every(({ untaken }) => untaken.includes(move)))).toEqual([]);
  });

  it("has a call as long as the link is up or coming up, and never two", () => {
    always(({ at }, { call }) => (call !== "none") === (at.link === "dialling" || at.link === "connected"), reach);
  });

  it("asks over the list only while the list is there and the user can answer", () => {
    always(({ at, context: { command } }) => !isOfList(command) || isHandsFree(at), choosing);
    const gone = choosing.steps.filter(({ event }) => event.type === "AWAY" && !event.list);
    expect(gone.some(({ from }) => isOfList(from.snapshot.context.command))).toBe(true);
    expect(gone.filter(({ after }) => isOfList(after.context.command))).toEqual([]);
  });

  it("puts the list away when the user is done with it, and not for any other question", () => {
    whenever(effect => effect.do === "hide_list", ({ from: { snapshot: { context } }, event }) => isOfList(context.command) && (event.type === "NO" || event.type === "ANSWER"), choosing.steps);
    const refused = choosing.steps.filter(({ event, from: { snapshot: { context } } }) => event.type === "NO" && event.key === context.command?.key && isOfList(context.command));
    expect(refused.length).toBeGreaterThan(0);
    expect(refused.filter(({ effects }) => !effects.some(({ do: does }) => does === "hide_list"))).toEqual([]);
  });

  it("follows the chat that is open, and none that was left", () => {
    always((snapshot, { following }) => following === isJoined(snapshot), reach);
  });

  it("has a timer run only where its end is waited for", () => {
    always(({ at }, { timers }) => timers.includes("cut_off") === (at.chat === "shaky"), reach);
    always(({ at }, { timers }) => !timers.includes("reopening") || at.chat === "unreachable", reach);
    always(({ at }, { timers }) => timers.includes("dying_away") === (at.question === "dying_away"));
  });

  it("waits for a chat only while one was asked for", () => {
    always(({ at, context }, { asked: one }) => at.chat !== "opening" || one === context.attempt, reach);
    always(({ at, context }) => (at.chat === "none") === !context.visit, reach);
  });

  it("makes nothing of an answer that comes too late", () => {
    const late = reach.steps.filter(({ event, from }) => "attempt" in event && event.attempt !== from.snapshot.context.attempt);
    expect(late.length).toBeGreaterThan(0);
    for (const { from, after, effects } of late) {
      expect(effects).toEqual([]);
      expect(after).toEqual(from.snapshot);
    }
  });

  it("says that all is back only until the next press", () => {
    for (const { after } of reach.steps.filter(({ event: { type } }) => type === "PRESS" || type === "HANDS_FREE_ON")) expect(after.context.recovered).toBe(false);
  });

  it("has a way on to a chat in reach and a call", () => {
    expect(stuck(reach.places, reach.steps, ({ snapshot: { at } }) => at.link === "connected" && at.chat === "live").map(story)).toEqual([]);
  });

  it("has a question as long as something is asked, and never two", () => {
    always(({ at, context }) => (at.question === "none") === (openId(context) === undefined));
    always(({ at, context }) => (at.command === "asking") === !!context.command);
  });

  it("sends what is asked about only at a yes to that very question", () => {
    // oxlint-disable-next-line unicorn/consistent-function-scoping -- it is this rule's
    const isYes = ({ event, from }: Stepped) => event.type === "ANSWER" && event.id === openId(from.snapshot.context) && !event.unclear && parseAnswer(event.text)?.is === "yes";
    whenever(effect => effect.do === "answer_words", isYes);
    whenever(effect => effect.do === "send_held", step => isYes(step) || step.event.type === "YES" ||
      (step.event.type === "ANSWER" && step.event.text === "send it as a message" && !step.event.unclear));
    whenever(effect => effect.do === "send_words", ({ event }) => event.type === "AS_MESSAGE" || (event.type === "ANSWER" && event.text === "send it as a message"));
  });

  it("gives up nothing that the user told the page without telling them", () => {
    const those = givingUp.steps.flatMap(step => step.event.type === "RUN" ? [{ ...step, event: step.event }] : []);
    const given = those.flatMap(({ from: { snapshot: { at, context } }, event, after, effects }) => {
      const before = at.command === "seeking" && event.looking ? context.sought : isAboutHeld(context.command) ? undefined : context.command;
      return before && before.text !== event.said.text ? [{ text: before.text.replace("?", ""), after, effects }] : [];
    });
    expect(new Set(given.map(({ after }) => after.at.command))).toEqual(new Set(["seeking", "asking"]));
    for (const { text, after, effects } of given) {
      const isTold = effects.some(effect => effect.do === "notice" && effect.text?.includes(text));
      expect(isTold || after.context.undone.some(({ words: { text: one } }) => one.includes(text))).toBe(true);
    }
  });

  it("forgets what it gave up only as it tells of it, or as the user says it again", () => {
    const lost = givingUp.steps.find(({ from, event, after, effects }) => from.snapshot.context.undone.some(one => !after.context.undone.includes(one) &&
      !(event.type === "RUN" && event.said.text === one.words.text) && !effects.some(effect => effect.do === "notice" && effect.text?.includes(one.words.text.replace("?", "")))));
    expect(lost && [...story(lost.from), JSON.stringify(lost.event)]).toBeUndefined();
  });

  it("tells of what it gave up before it asks, and once it has done the rest", () => {
    always(({ at, context: { undone } }) => at.command !== "asking" || !undone.length, givingUp);
    const over = givingUp.steps.filter(({ from, event }) => from.snapshot.context.undone.length && (event.type === "FOUND" || (event.type === "ASKING" && event.anew)));
    const owned = over.filter(({ after }) => !after.context.undone.length);
    expect(new Set(owned.map(({ event }) => event.type))).toEqual(new Set(["FOUND", "ASKING"]));
    const late = over.filter(({ event, from: { snapshot: { at, context } } }) => event.type === "FOUND" && (at.command !== "seeking" || event.job !== context.job));
    expect(over.length).toBe(owned.length + late.length);
    whenever(effect => effect.do === "say_anew", ({ effects }) => {
      const last = effects.map(effect => effect.do).lastIndexOf("say_anew");
      return !effects.slice(last).some(effect => effect.do === "tell") && !effects.slice(0, last).some(effect => effect.do === "put_question");
    }, givingUp.steps);
  });

  it("looks for what is in doubt only once the user has said so", () => {
    whenever(effect => effect.do === "seek", ({ event }) => event.type !== "RUN" || !event.said.doubts.length);
  });

  it("makes nothing of an answer to another question than the open one", () => {
    const others = [...commands.steps, ...asking.steps].filter(({ event }) => event.type === "ANSWER" && event.id === "another");
    expect(others.length).toBeGreaterThan(0);
    for (const { from, after, effects } of others) {
      expect(effects.map(effect => effect.do)).toEqual(["notice"]);
      expect(after).toEqual(from.snapshot);
    }
  });

  it("takes no answer from an open microphone while the question is being said", () => {
    always(({ at, context }, { aloud, timers }) => at.question !== "open" || (!timers.includes("dying_away") && aloud?.id !== openId(context)));
  });

  it("reads out a question only while it is open", () => {
    whenever(effect => effect.do === "read_question", ({ after: { context } }) => context.reading!.id === openId(context), all.flatMap(({ steps }) => steps));
    always(({ context }) => [...context.playing.map(one => one.words), ...context.unsaid].every(({ question }) => question === undefined || question === openId(context)), reading);
  });

  it("goes on with all else that is said as a question is over", () => {
    const those = reading.steps.filter(({ event, effects }) => event.type === "ASKING" && effects.some(effect => effect.do === "stop"));
    expect(those.length).toBeGreaterThan(0);
    expect(those.some(({ from }) => besidesQuestions(from.snapshot.context).length > 0)).toBe(true);
    for (const { from, after } of reading.steps.filter(({ event }) => event.type === "ASKING")) expect(besidesQuestions(after.context)).toEqual(besidesQuestions(from.snapshot.context));
  });

  it("reads again only what is still asked", () => {
    whenever(effect => effect.do === "read_again", ({ from: { snapshot: { context } }, event }) => {
      const id = event.type === "TALKED_OVER" ? event.id : context.begun?.said.over?.id;
      return id !== undefined && id === openId(context);
    }, listening.steps);
  });

  it("reads again only the reading that was talked over, and none of a chat that was left", () => {
    whenever(effect => effect.do === "read_again", ({ from: { snapshot }, event }) => {
      const { context } = snapshot;
      const nth = event.type === "TALKED_OVER" ? event.reading : context.begun?.said.over?.reading;
      return nth === context.reading!.nth && isBeingRead(snapshot) && isJoined(snapshot);
    }, listening.steps);
  });

  it("leaves the reading of a question with its chat, and only then", () => {
    const those = asking.steps.filter(({ event, from }) => event.type === "SELECT" && isBeingRead(from.snapshot));
    const seen = new Set<string>();
    for (const { from: { snapshot }, event } of those) {
      const was = snapshot.at.question;
      const stays = event.type === "SELECT" && event.chat === snapshot.context.visit?.id;
      seen.add(`${was} ${stays}`);
      const { snapshot: after, effects } = deskChart.next(snapshot, event);
      expect(after.at.question).toBe(stays ? was : "on_screen");
      expect(effects.some(effect => effect.do === "stop_timer" && effect.timer === "dying_away")).toBe(!stays && was === "dying_away");
    }
    expect(seen.size).toBe(4);
  });

  it("reads out no question that was put before the user came to the chat", () => {
    whenever(effect => effect.do === "read_question", ({ from: { snapshot: { context } }, event }) => event.type !== "WORDED" || event.visit === context.attempt);
    expect(asking.steps.some(({ from: { snapshot: { context } }, event }) => event.type === "WORDED" && event.visit !== context.attempt && event.id === context.put)).toBe(true);
  });

  it("reads again only to a user who listens", () => {
    whenever(effect => effect.do === "read_again", ({ from: { snapshot: { at } } }) => isHandsFree(at) && at.link === "connected", listening.steps);
  });

  it("lets only the first reading of a question be stopped", () => {
    whenever(effect => effect.do === "read_again", ({ after }) => !after.context.reading!.stoppable, listening.steps);
  });

  it("asks about ending a turn as long as that is in doubt, and waits for no more than one", () => {
    always(({ at, context }) => at.turn.startsWith("doubtful") === !!context.doubtfulCancel, turns);
    always(({ at }, { ending }) => (at.turn === "cancelling" || at.turn === "doubtful_meanwhile") === !!ending, turns);
  });

  it("asks nothing else while it asks about ending a turn, and all of it after that", () => {
    const doubtful = together.places.filter(({ snapshot }) => snapshot.context.doubtfulCancel);
    expect(doubtful.some(({ snapshot }) => snapshot.context.question?.aloud)).toBe(true);
    expect(doubtful.some(({ snapshot }) => snapshot.context.command)).toBe(true);
    always(({ context }, { aloud }) => !context.doubtfulCancel || !aloud || aloud.id === openId(context), together);
    always(snapshot => !snapshot.context.doubtfulCancel || (!shownOf(snapshot).question && !shownOf(snapshot).command), together);
    always(({ at, context }) => (at.question === "none") === (openId(context) === undefined), together);
    const asked = together.steps.flatMap(({ effects, after }) => effects.flatMap(effect => (effect.do === "put_question" || effect.do === "read_question") && after.context.doubtfulCancel ? [[effect.id, openId(after.context)]] : []));
    expect(asked.length).toBeGreaterThan(0);
    for (const [id, open] of asked) expect(id).toBe(open);
  });

  it("ends a turn only at a tap, at words that leave no doubt, or at a yes to whether to", () => {
    const agrees = ({ event, from: { snapshot: { context } } }: (typeof turns.steps)[number]) =>
      event.type === "ANSWER" && event.text === "yes" && !event.unclear && !!context.doubtfulCancel && event.id === openId(context);
    whenever(effect => effect.do === "cancel_turn", step => step.event.type === "CANCEL" || (step.event.type === "CANCEL_SAID" && !step.event.why) || agrees(step), turns.steps);
    expect(turns.steps.some(step => agrees(step) && step.effects.some(effect => effect.do === "cancel_turn"))).toBe(true);
  });

  it("falls silent before anything else at a spoken cancel", () => {
    const those = turns.steps.filter(({ event }) => event.type === "CANCEL_SAID");
    expect(those.length).toBeGreaterThan(0);
    for (const { effects } of those) expect(effects[0]).toEqual({ do: "stop_speaking" });
  });

  it("asks nothing about a turn once the user has gone elsewhere", () => {
    whenever(effect => effect.do === "turn_to", ({ after }) => !after.context.doubtfulCancel, turns.steps);
  });

  it("is saying something just when something is heard, or sure to be", () => {
    always(snapshot => (snapshot.at.speech === "saying") === shownOf(snapshot).speaking, speech);
    always(({ at, context }) => (at.speech === "silent") === !context.playing.length, speech);
    always(({ context }, { player }) => context.playing.map(({ key }) => key).join() === player.join(), speech);
    always(({ at, context }) => at.link === "connected" || !context.playing.length, speech);
  });

  it("says nothing while the user holds the button, nor what nobody asked for in quiet hours", () => {
    whenever(effect => effect.do === "say", ({ event, from }) => event.type !== "SAY" || (from.snapshot.at.microphone !== "holding" && (!event.quiet || !!event.words.wanted)), speech.steps);
  });

  it("says at once what was asked for, quiet hours or not", () => {
    const those = speech.steps.filter(({ event, from }) => event.type === "SAY" && event.words.wanted && from.snapshot.at.microphone !== "holding" && from.snapshot.at.link === "connected");
    expect(those.length).toBeGreaterThan(0);
    for (const { effects } of those) expect(effects.map(effect => effect.do)).toContain("say");
  });

  it("never has two milestones on their way, nor two within a minute unless all are wanted", () => {
    always(({ context }) => context.playing.filter(({ milestone }) => milestone).length < 2, speech);
    whenever(isMilestone, ({ event, from: { snapshot: { context } } }) => {
      const { progress, at } = event.type === "SAY" ? event : { progress: "some", at: 0 };
      return progress === "all" || at - context.milestoneAt >= MINUTE;
    }, speech.steps);
  });

  // How often it is given is how often it is said, waits, was held back or is over.
  it("loses no reply without its turn being told", () => {
    const broken = [...speech.steps, ...resuming.steps].find(({ from, event, after, effects }) => {
      const given = event.type === "SAY" ? count([event.words]) : event.type === "LEFT" && event.turn ? 1 : 0;
      const over = effects.filter(({ do: what }) => what === "turn_silent").length;
      // Else it was held back until then.
      const anew = event.type === "OVERTAKEN" ? count(effects.flatMap(effect => effect.do === "say_anew" ? [effect.words] : [])) : 0;
      // It is forgotten, and shouldn't be (#486).
      const forgotten = event.type === "PLAYED" && from.snapshot.context.asked && !after.context.asked ? count(from.snapshot.context.heldBack) : 0;
      return inHand(from.snapshot) + given + anew !== inHand(after) + over + forgotten;
    });
    expect(broken && [...story(broken.from), JSON.stringify(broken.event)]).toBeUndefined();
  });

  it("has a reply either read aloud or marked as unread, and says so as it marks one", () => {
    whenever(effect => effect.do === "say" && effect.words.source === "reply", ({ after }) => after.context.told.includes("20"), speech.steps);
    const unheard = speech.steps.filter(({ event, from }) => event.type === "SAY" && event.words.source === "reply" && !event.quiet && from.snapshot.at.microphone !== "holding" && from.snapshot.at.link !== "connected");
    expect(unheard.length).toBeGreaterThan(0);
    for (const { after, effects } of unheard) {
      expect(after.context.unspoken).toEqual(["20"]);
      expect(effects.map(effect => effect.do)).toContain("notice");
    }
  });

  it("keeps something waiting only as long as the button is held, whatever ends that", () => {
    expect(speech.steps.some(({ from, event }) => event.type === "MICROPHONE_OFF" && from.snapshot.context.unsaid.length)).toBe(true);
    always(({ at, context }) => !context.unsaid.length || at.microphone === "holding", speech);
  });

  it("stops all that is said at a word, and says nothing that waited", () => {
    const those = speech.steps.filter(({ event }) => event.type === "STOP_SPEAKING");
    expect(those.length).toBeGreaterThan(0);
    for (const { from, after, effects } of those) {
      expect(effects.flatMap(effect => effect.do === "stop" ? [effect.key] : [])).toEqual(from.snapshot.context.playing.map(({ key }) => key));
      expect([...after.context.playing, ...after.context.unsaid]).toEqual([]);
    }
  });

  it("takes no progress for news once there is a reply, but goes on with what is being heard", () => {
    const those = speech.steps.filter(({ event }) => event.type === "OVERTAKEN");
    expect(those.some(({ after }) => after.context.unsaid.length)).toBe(true);
    for (const { from: { snapshot: { context: { playing } } }, after, effects } of those) {
      expect(after.context.unsaid.every(({ late }) => late)).toBe(true);
      const heard = playing[0]?.prepared ? playing[0].key : undefined;
      expect(effects.some(effect => effect.do === "stop" && effect.key === heard)).toBe(false);
    }
    whenever(effect => effect.do === "say" && !!effect.words.late, ({ effects }) => !effects.some(effect => isMilestone(effect) && effect.do === "say" && effect.words.late), speech.steps);
  });

  it("begins afresh in another chat", () => {
    const those = speech.steps.filter(({ event, from }) => event.type === "TURNED" && from.snapshot.context.milestoneAt === 0 && from.snapshot.context.told.length);
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect(after.context).toMatchObject({ told: [], unspoken: [], milestoneAt: -Infinity });
  });

  it("hasn’t read aloud what it takes back", () => {
    const those = resuming.steps.filter(({ event, from: { snapshot: { context } } }) => event.type === "GOES_ON" && context.playing.some(({ words: { source, request: whose } }) => source === "reply" && whose === event.request));
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect(after.context.told).toEqual([]);
  });

  it("marks a reply that failed, unless the user chose to go without", () => {
    const those = speech.steps.filter(({ event, from }) => event.type === "PLAYED" && event.reason === "failed" && from.snapshot.context.playing.some(({ key, words: one }) => key === event.key && one.source === "reply"));
    expect(those.length).toBeGreaterThan(0);
    for (const { event, from, effects, after } of those) {
      const declined = event.type === "PLAYED" && event.declined && !from.snapshot.context.playing.find(({ key }) => key === event.key)!.words.wanted;
      expect(effects.some(effect => effect.do === "notice")).toBe(!declined);
      expect(after.context.told).toEqual([]);
      if (!declined) expect(after.context.unspoken).toEqual(["20"]);
    }
  });

  it("listens anew as it starts and ends being heard", () => {
    const those = speech.steps.filter(({ from, after }) => after.at.link === "connected" && shownOf(from.snapshot).speaking !== shownOf(after).speaking);
    expect(those.length).toBeGreaterThan(0);
    for (const { effects } of those) expect(effects).toContainEqual({ do: "tune" });
  });

  it("fills a silence only while the user waits, with a chat in reach and a call, and nothing else going on", () => {
    whenever(isFiller, ({ event, from: { snapshot: { at, context } } }) => event.type === "WORDS_DUE" && event.wanted && !event.busy &&
      (event.standing === "running" || event.standing === "queued") && at.waiting === "waiting" && at.link === "connected" && at.chat === "live" &&
      at.question === "none" && at.speech === "silent" && !context.playing.length, filling.steps);
  });

  it("waits for the next words just as long as there is something to wait for", () => {
    always(({ at }, { timers }) => timers.includes("words") === (at.waiting === "waiting"), filling);
    always(({ at }) => at.waiting === "idle" || at.link === "connected", filling);
  });

  it("sounds once what was said is sent, unless something else does", () => {
    whenever(effect => effect.do === "tone", ({ event, from: { snapshot } }) =>
      event.type === "REQUEST_SENT" && event.wanted && !event.talking && !snapshot.context.playing.length, filling.steps);
  });

  it.each<[string, (event: Event, visit?: string) => boolean]>([
    ["the user wants silence", ({ type }) => type === "STOP_SPEAKING" || type === "QUIET"],
    ["the user is elsewhere", (event, visit) => event.type === "SELECT" && event.chat !== visit],
    ["the call is over", ({ type }) => type === "LINK_LOST" || type === "HANDS_FREE_ON"],
    ["the turn was cancelled", (event, visit) => event.type === "CANCEL_OVER" && event.outcome === "cancelled" && event.chat.id === visit],
    ["the reply is there", event => event.type === "WORDS_DUE" && event.standing === "over"],
  ])("says no more once %s", (_, is) => {
    const those = filling.steps.filter(({ event, from }) => from.snapshot.at.waiting === "waiting" && is(event, from.snapshot.context.visit?.id));
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect(after.at.waiting).toBe("idle");
  });

  it("gives way at once to the user, and to a reply unless it has begun", () => {
    const those = filling.steps.filter(({ event, from }) => (event.type === "GOES_ON" || event.type === "OVERTAKEN") && from.snapshot.context.playing.some(({ words: { filler } }) => filler));
    expect(new Set(those.map(({ event }) => event.type)).size).toBe(2);
    for (const { event, from, after } of those) {
      const begun = from.snapshot.context.playing.filter(({ words: { filler }, prepared }) => filler && prepared);
      expect(after.context.playing.filter(({ words: { filler } }) => filler)).toEqual(event.type === "OVERTAKEN" ? begun : []);
    }
  });

  it("says what the agent does only from its own words, not in the first ones, and not twice", () => {
    const those = filling.steps.filter(({ event, effects }) => event.type === "WORDS_DUE" && effects.some(effect => effect.do === "say_anew" && !effect.words.filler));
    expect(those.length).toBeGreaterThan(0);
    for (const { event, from: { snapshot: { context } }, effects } of those) {
      expect(context.nth).toBeGreaterThan(0);
      expect(effects).toContainEqual({ do: "say_anew", words: context.untold });
      expect(event.type === "WORDS_DUE" && event.at - context.milestoneAt).toBeGreaterThanOrEqual(MINUTE); // no sooner than progress is wanted
    }
  });

  it("says nothing of what the agent did before the request", () => {
    const those = filling.steps.filter(({ event, from, effects }) => event.type === "REQUEST_SENT" && from.snapshot.context.untold && effects.some(effect => effect.do === "start_timer"));
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect(after.context.untold).toBeUndefined();
  });

  it("is hands-free just as long as there is a call for that", () => {
    always(({ at }, { call }) => isHandsFree(at) === (call === "hands_free"), listening);
    always(({ at }, { call }) => isHandsFree(at) === (call === "hands_free"), reach);
  });

  it("knows what is being said as long as somebody says it", () => {
    always(({ at, context }) => (at.microphone === "holding" || at.microphone === "hearing") === !!context.begun, listening);
  });

  it("either has what was said written down, or says that it was dropped", () => {
    const over = listening.steps.filter(({ from, after }) => from.snapshot.at.microphone === "hearing" && after.at.microphone !== "hearing");
    expect(over.length).toBeGreaterThan(0);
    for (const { from, effects } of over) {
      const became = effects.flatMap(effect => effect.do === "write_down" || effect.do === "drop_words" ? [effect] : []);
      expect(became.map(one => one.said)).toEqual([from.snapshot.context.begun!.said]);
      if (became[0].do === "drop_words") expect(effects.some(effect => effect.do === "notice" && effect.text)).toBe(true);
    }
  });

  it("takes for an answer only what was begun once the question was heard to its end", () => {
    const those = listening.steps.filter(({ event }) => event.type === "SPEECH_BEGAN");
    expect(new Set(those.map(kindOf))).toEqual(new Set(["answers", "over", "request"]));
    for (const step of those.filter(({ from }) => isHandsFree(from.snapshot.at))) {
      const { at, context } = step.from.snapshot;
      expect(kindOf(step) === "answers").toBe(at.question === "open");
      if (kindOf(step) === "over") {
        expect([context.reading!.stoppable, context.reading!.id]).toEqual([true, openId(context)]);
        expect(step.after.context.begun!.said.over).toEqual({ id: openId(context), reading: context.reading!.nth });
        expect([!!context.asked?.asking, step.event]).toMatchObject([false, { uninterrupted: false }]);
      }
      expect(step.effects.some(effect => effect.do === "go_on")).toBe(kindOf(step) === "request");
    }
  });

  it("reads what the user was talking over once more if that is dropped", () => {
    const those = listening.steps.filter(({ event, from: { snapshot } }) => {
      const { at, context } = snapshot;
      const over = context.begun?.said.over;
      return event.type === "CUT_SHORT" && at.link === "connected" && over?.id === openId(context) && over?.reading === context.reading?.nth && isBeingRead(snapshot);
    });
    expect(those.length).toBeGreaterThan(0);
    for (const { effects } of those) expect(effects.map(effect => effect.do)).toContain("read_again");
  });

  it("looks at the microphone again after all that the user does to it", () => {
    const does = ["MUTE", "AWAY", "SPEECH_ENDED", "HANDS_FREE_ON"];
    const those = listening.steps.filter(({ event, from, after }) => does.includes(event.type) && isHandsFree(after.at) &&
      (event.type === "AWAY" || from.snapshot.at.microphone !== after.at.microphone || from.snapshot.context.muted !== after.context.muted));
    expect(new Set(those.map(({ event }) => event.type))).toEqual(new Set(does));
    for (const { effects } of those) expect(effects.at(-1)).toEqual({ do: "tune" });
  });

  it("begins hands-free with the user heard, though they muted the last", () => {
    const those = listening.steps.filter(({ event, from }) => event.type === "HANDS_FREE_ON" && from.snapshot.context.muted);
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect(after.context.muted).toBe(false);
  });

  it("knows which question the button was last pressed over", () => {
    const those = listening.steps.filter(({ event }) => event.type === "PRESS");
    expect(those.some(({ from }) => openId(from.snapshot.context))).toBe(true);
    for (const { from, after } of those) expect(after.context.pressedOver).toBe(openId(from.snapshot.context));
  });

  it("says that all is back only to who isn’t talking", () => {
    const those = reach.steps.filter(({ event, from: { snapshot: { at } } }) => event.type === "LINK_OPENED" && event.reason === "recovery" && at.link === "dialling");
    expect(new Set(those.map(({ from }) => from.snapshot.at.microphone))).toEqual(new Set(["idle", "holding", "hands_free"]));
    for (const { from: { snapshot }, after } of those) expect(after.context.recovered).toBe(snapshot.context.recovered || snapshot.at.microphone === "idle");
  });

  it("knows how far each request is", () => {
    for (const part of [requests, resuming, writing]) {
      always(({ at, context: { asked } }) => at.request === (!asked ? "nothing_asked" : asked.saying ? "being_said" : asked.rest ? "may_go_on" : "said"), part);
      always(({ context }, world) => ofRequest(context).every(({ request: one, saying }) => saying === world.writing.filter(other => other === one).length), part);
    }
  });

  it("waits a moment for more just as long as something may go on", () => {
    always(({ context }, { pausing }) => ofRequest(context).filter(({ rest }) => rest).length === pausing.length &&
      ofRequest(context).every(({ request: one, rest }) => !!rest === pausing.includes(one)), requests);
  });

  it("does nothing about a request while more of it is being said", () => {
    whenever(effect => effect.do === "take_up", ({ event, from: { world } }) => event.type === "WENT_ON" && world.writing.filter(one => one === event.said.request).length === 1, requests.steps);
  });

  // By how many words there are: said so far, new, and dealt with one way or another.
  it("loses nothing that the user said, but what waited for more in a chat that they left", () => {
    const broken = requests.steps.find(({ event, from, after, effects }) => {
      const given = event.type === "UNSENT" ? event.words : (event.type === "WENT_ON" || event.type === "TAKEN_UP") && event.words ? [event.words] : [];
      const over = effects.flatMap(effect => dealtWith.has(effect.do) && "words" in effect ? [effect.words as Utterance] : []);
      const dropped = effects.filter(effect => effect.do === "notice").length ? [wholes[3]] : [];
      // What already waited for more is lost to the next that does, and shouldn't be (#486).
      const waits = effects.filter(effect => effect.do === "wait_for_more").length;
      const isLeft = (one: SpokenRequest) => event.type === "GONE_ELSEWHERE" || (event.type === "TAKEN_UP" && !!waits && event.words.request === one);
      const left = ofRequest(from.snapshot.context).flatMap(({ request: one, rest }) => rest && isLeft(one) ? [rest.words] : []);
      if (waits > 1) return false;
      return lengthOf(unsaidOf(from.snapshot.context)) + lengthOf(given) !== lengthOf(unsaidOf(after.context)) + lengthOf([...over, ...dropped, ...left]);
    });
    expect(broken && [...story(broken.from), JSON.stringify(broken.event), JSON.stringify(broken.effects)]).toBeUndefined();
  });

  it("begins another request once the user has heard something back, or gone elsewhere", () => {
    const those = requests.steps.filter(({ event, from: { snapshot: { context } } }) =>
      event.type === "GONE_ELSEWHERE" || (event.type === "ALOUD" && event.words.source === "reply" && event.words.request === context.asked?.request));
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect([after.at.request, after.context.asked, after.context.heldBack]).toEqual(["nothing_asked", undefined, []]);
  });

  it("holds back what is to be said of a request until all of it is with the agent", () => {
    const those = resuming.steps.filter(({ event, effects, from: { snapshot: { context } } }) => (event.type === "SAY" || event.type === "SAY_HELD") &&
      effects.some(effect => effect.do === "say" && !!context.asked && effect.words.request === context.asked.request && effect.words.source !== "announcement"));
    expect(new Set(those.map(({ event }) => event.type))).toEqual(new Set(["SAY", "SAY_HELD"]));
    for (const { event, from } of those) expect([event, from.world.writing]).toMatchObject([{ unsent: false }, []]);
  });

  it("sends the agent nothing that was for a question, the page’s own or maybe not the user’s", () => {
    const those = writing.steps.flatMap(({ event, effects }) => event.type === "WRITTEN" && (event.said.answers || event.said.over || event.own || event.stray) ? [{ event, effects }] : []);
    expect(those.length).toBeGreaterThan(0);
    for (const { event, effects } of those) {
      expect(effects.some(effect => (effect.do === "obey" || effect.do === "take_up") && effect.words.text === event.words.text)).toBe(false);
      // A yes to it is one that was heard as an answer, for sure.
      const yes = effects.some(effect => effect.do === "give_answer" && effect.text !== "No.");
      if (yes) expect([!!event.said.answers, event.own, event.stray]).toEqual([true, false, undefined]);
    }
  });

  it("never leaves the user without a word on what was said over a question, whether that is still open or not", () => {
    const those = writing.steps.flatMap(({ event, effects, from }) =>
      event.type === "WRITTEN" && event.said.over && event.words.text && !event.own ? [{ effects, open: event.said.over.id === askedId(from.snapshot.context) }] : []);
    expect(new Set(those.map(({ open }) => open))).toEqual(new Set([true, false]));
    for (const { effects } of those) expect(effects.some(({ do: what }) => what === "notice" || what === "give_answer")).toBe(true);
  });

  it("may be gone on with only until its question is heard", () => {
    const those = writing.steps.filter(({ after }) => after.context.asked?.asking);
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect([isHandsFree(after.at), after.at.link]).toEqual([true, "connected"]);
  });

  it("clears what is held after a while, but not as long as the user looks at it, or can’t", () => {
    always(({ context: { listing, away, command: open, resting } }, { hidden }) => resting === (listing || away || hidden || isAboutHeld(open)), looking);
    always(({ context }, { clearing }) => clearing.toSorted((a, b) => a - b).join() === (context.resting ? "" : keysOf(context.held).join()), looking);
  });

  it("keeps all that was held here until the user has it sent", () => {
    const lost = keeping.steps.find(({ event, from: { snapshot: { context } }, after, effects }) => {
      const sent = effects.flatMap(effect => effect.do === "send_anyway" ? [effect.words.text] : []);
      const kept = event.type === "HOLD" && event.words.chat.id === context.visit?.id ? [event.words.text] : [];
      const [before, now] = [context, after.context].map(({ held, unsent }) => [...held, ...unsent].map(({ text }) => text));
      // Of the unsent it is only the last twenty.
      return after.context.unsent.length < 20 && [...before, ...kept].toSorted().join() !== [...now, ...sent].toSorted().join();
    });
    expect(lost && [...story(lost.from), JSON.stringify(lost.event)]).toBeUndefined();
    always(({ context: { held, unsent } }) => new Set(keysOf([...held, ...unsent])).size === held.length + unsent.length, keeping);
  });

  it("sends what was held only as the user says so, once, and no command from another chat", () => {
    whenever(effect => effect.do === "send_anyway", ({ event, from: { snapshot: { context } }, effects }) => {
      const key = event.type === "SEND_HELD" ? event.key : context.command?.ask.kind === "held" ? context.command.ask.held : undefined;
      const one = [...context.held, ...context.unsent].find(other => other.key === key);
      const those = effects.flatMap(effect => effect.do === "send_anyway" ? [effect] : []);
      return (event.type === "SEND_HELD" || event.type === "YES") && those.length === 1 && those[0].words.text === one?.text && !those[0].words.doubts.length &&
        (one.chat.id === context.visit?.id || !one.text.startsWith("New"));
    }, keeping.steps);
  });

  it("puts away what the user says, and no other", () => {
    const those = keeping.steps.filter(({ event }) => event.type === "DISMISS_HELD");
    for (const { event, from, after, effects } of those) {
      if (event.type !== "DISMISS_HELD") continue;
      const before = keysOf(from.snapshot.context.held);
      const left = before.filter(key => key !== event.key && (!event.all || key > event.key));
      expect(keysOf(after.context.held)).toEqual(left);
      expect(effects.filter(effect => effect.do === "tell")).toHaveLength(event.aloud ? 1 : 0);
    }
    expect(new Set(those.map(({ from, after }) => from.snapshot.context.held.length - after.context.held.length))).toEqual(new Set([0, 1, 2]));
  });

  it("clears nothing that the user may not have meant without asking", () => {
    const those = keeping.steps.filter(({ event }) => event.type === "ABOUT_HELD" && event.unsure);
    expect(those.some(({ after }) => after.context.command?.ask.kind === "clear")).toBe(true);
    for (const { from, after } of those) expect(after.context.held).toEqual(from.snapshot.context.held);
  });

  it("lets the user clear what is held in the middle of a question, which that doesn’t answer", () => {
    const those = answering.steps.filter(({ event, from: { snapshot: { context } } }) => event.type === "WRITTEN" && event.said.answers === openId(context) && context.held.length);
    expect(those.length).toBeGreaterThan(0);
    for (const { from: { snapshot }, after, effects } of those) {
      expect(effects[0]).toEqual({ do: "dismiss_held", key: snapshot.context.held.at(-1)!.key, all: false });
      expect(effects.some(effect => effect.do === "give_answer")).toBe(false);
      expect([after.at.question, after.context.held.length]).toEqual([snapshot.at.question, snapshot.context.held.length - 1]);
    }
  });

  it("asks about what is held as long as it is there to send, but for what the user says of it", () => {
    const those = keeping.steps.filter(({ from: { snapshot: { context: { command: open } } }, event }) =>
      open?.ask.kind === "held" && "key" in event && event.key === open.ask.held && (event.type === "SEND_HELD" || (event.type === "DISMISS_HELD" && !event.aloud)));
    expect(new Set(those.map(({ event }) => event.type)).size).toBe(2);
    for (const { after } of those) expect(after.context.command).toBeUndefined();
  });

  it("is about to tell of what is held just as long as there is something, and nobody was told", () => {
    always(({ at }, { timers }) => timers.includes("news") === (at.held === "due"), keeping);
    always(({ at, context: { news, held } }) => news.every(key => keysOf(held).includes(key)) && (at.held !== "told" || !news.length), keeping);
  });

  it("tells how many weren’t sent, once, until the user has done something about it", () => {
    const tells = keeping.steps.filter(({ event }) => event.type === "NEWS_DUE");
    expect(new Set(tells.map(({ from }) => from.snapshot.context.news.length))).toEqual(new Set([1, 2]));
    for (const { from, effects, after } of tells) {
      expect(after.at.held).toBe("told");
      const text = from.snapshot.context.news.length === 1 ? "One message wasn’t sent." : "2 messages weren’t sent.";
      expect(effects[0]).toEqual({ do: "say_anew", words: { text, source: "announcement", aside: true, news: true } });
    }
    const heeded = keeping.steps.filter(({ event, effects }) => event.type === "DISMISS_HELD" || effects.some(effect => effect.do === "send_anyway"));
    expect(new Set(heeded.map(({ event }) => event.type))).toEqual(new Set(["SEND_HELD", "DISMISS_HELD", "YES"]));
    for (const { after } of heeded) expect([after.at.held, after.context.news]).toEqual(["not_told", []]);
    const again = keeping.steps.filter(({ from, after }) => from.snapshot.at.held === "told" && after.at.held !== "told");
    expect(new Set(again.map(({ event }) => event.type))).toEqual(new Set(["SEND_HELD", "DISMISS_HELD", "ASKED_ELSE", "ABOUT_HELD", "YES", "NO"]));
    for (const { event, from } of again) if (event.type === "ASKED_ELSE") expect(from.snapshot.context.held).toEqual([]);
  });

  it("holds nothing of the chat before", () => {
    const those = keeping.steps.filter(({ event, effects, from }) => event.type === "SELECT" && from.snapshot.context.held.length && effects.some(effect => effect.do === "turn_to"));
    expect(those.length).toBeGreaterThan(0);
    for (const { after } of those) expect([after.context.held, after.context.news, after.context.command]).toEqual([[], [], undefined]);
  });

  it("has a way on to where nothing is asked of the agent", () => {
    expect(stuck(requests.places, requests.steps, ({ snapshot: { at, context } }) => at.request === "nothing_asked" && !context.earlier.length).map(story)).toEqual([]);
  });

  it("has a way on to an idle microphone", () => {
    expect(stuck(listening.places, listening.steps, ({ snapshot: { at } }) => at.microphone === "idle").map(story)).toEqual([]);
  });

  it("has a way on to silence", () => {
    expect(stuck(speech.places, speech.steps, ({ snapshot: { at } }) => at.speech === "silent" && at.link === "connected").map(story)).toEqual([]);
  });

  it("has a way on to where no turn is asked about", () => {
    expect(stuck(turns.places, turns.steps, ({ snapshot: { at } }) => at.turn === "untouched" && at.chat === "joining").map(story)).toEqual([]);
  });

  it("has a way on to where nothing is asked", () => {
    expect(stuck(asking.places, asking.steps, ({ snapshot: { at } }) => at.question === "none" && at.command === "idle" && at.chat === "joining").map(story)).toEqual([]);
  });
});

const intro = `# What the Voice page is doing

Made from the chart itself (\`slop-bot/web-console/src/voice/chart/\`) by
\`npx vitest run src/voice/chart/desk_chart.test.ts -u\` in \`slop-bot/web-console\`.
Don't edit it: that test fails when it is stale.

The regions go on side by side, and an event is for all that have anything to do
with it. A state's moves are tried in order, and the first whose condition holds
is taken. "Does" is what the page (\`voice_desk.ts\`) then carries out, in that
order, and what comes of it is told to the chart as another event.

Three things have no state here, as they follow from all the rest: whether the
microphone listens (\`listens\`), whether what is said now is for the open question
(\`isForAnswer\`), and whether it is calm enough to tell of what is held
(\`isCalm\`). The page looks at the first after what may change it, and at the last
after everything; the second is looked at as the user begins to speak.

What isn't here at all: how words are understood, the outbox, the settings, which
prompts are still to be answered (\`replies.ts\`), and when the user last answered
or asked for another chat (\`repeats.ts\`).
`;

it("is as the docs have it", async () => {
  const moves = reach.moves.map(({ effects: _effects, ...move }, i) => Object.assign(move, { effects: new Set(all.flatMap(({ moves: those }) => Array.from(those[i].effects))) }));
  await expect(`${intro}\n${describeChart(deskChart, moves)}\n`).toMatchFileSnapshot("../../../../docs/voice_chart.md");
});
