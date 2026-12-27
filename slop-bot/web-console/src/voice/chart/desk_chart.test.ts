import type { Mode } from "@slop-factory/voice";
import { describe, expect, it } from "vitest";
import { describeChart } from "../../test/chart_drawing";
import { explore, pathTo, stuck, type Step } from "../../test/explore";
import type { Ask } from "../command_question";
import type { Question } from "../outbox";
import { parseAnswer } from "../phrases";
import type { ChatState, Snapshot as Opened } from "../voice_chat";
import { deskChart, type Context, type DeskSnapshot, type Effect, type Event, type Timer } from "./desk_chart";
import { openId } from "./question_region";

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
  wording?: string;
  aloud?: { id: string; left: number };
  // The daemon was asked to end a turn, and hasn't answered.
  ending?: boolean;
}

type Regions = typeof deskChart.regions;
type Stepped = Step<Regions, Context, Event, Effect, World>;
type Kind = Event["type"];

const opened: Opened = { chat: undefined as never, messages: [], cursor: "" };
const chat = { id: "7", title: "Garden" };
const running = { chat, turn: "10" };
const said = { chat, text: "Open ticket 47", doubts: [] };
const doubts = [{ words: "47", reason: "critical" as const }];
const toTicket = { do: "switch", to: { kind: "ticket", id: "47" } } as const;
const choices = ["Kitchen", "Cellar"].map((title, i): ChatState => ({ id: String(i), title, scope: { kind: "global", target: "" } }) as ChatState);

const sending: Question = { key: 1, why: "doubts", chat, text: "Merge ticket 47", doubts, aloud: true };
const questions = [undefined, sending, { ...sending, aloud: false }];
const asks: Ask[] = [
  { kind: "confirm", command: toTicket, doubts }, { kind: "which", name: "chat", choices, more: false }, { kind: "none", target: toTicket.to },
  { kind: "held", held: 3 }, { kind: "unconfirmed", wanted: { requestId: "r", title: "New chat", scope: { kind: "global", target: "" } } },
];
const answers = [["yes", false], ["yes", true], ["no", false], ["48", false], ["the first one", false], ["send it as a message", false], ["dismiss all", false], ["banana", false]] as const;
const words = { text: "Is that right?", source: "announcement" } as const;
const long = { ...words, text: "Plant the garden. ".repeat(15) };

// Each kind of event, in the variants that make a difference. A new kind has to
// be put here for this to compile.
const variants: { [T in Kind]: (context: Context, world: World) => Extract<Event, { type: T }>[] } = {
  PRESS: () => [{ type: "PRESS" }],
  HANDS_FREE_ON: () => [{ type: "HANDS_FREE_ON" }],
  HANDS_FREE_OFF: () => [true, false].map(stays => ({ type: "HANDS_FREE_OFF", stays })),
  REDIAL: () => (["first", "recovery"] as const).map(reason => ({ type: "REDIAL", reason })),
  LINK_OPENED: () => (["first", "recovery"] as const).flatMap(reason => [true, false].map(idle => ({ type: "LINK_OPENED" as const, reason, idle }))),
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
  RUN: () => [[], doubts].map(all => ({ type: "RUN", command: toTicket, said: { ...said, doubts: all } })),
  MAKE_CHAT: () => [{ type: "MAKE_CHAT" }],
  ASK: () => asks.map(ask => ({ type: "ASK", said, ask })),
  GO_TO: () => [{ type: "GO_TO", chat: "8", made: true }],
  FOUND: ({ job }) => [{ type: "FOUND", job }, { type: "FOUND", job, problem: "It is busy." }, { type: "FOUND", job: job - 1, problem: "It is busy." }],
  YES: ({ keys }) => [keys, keys - 1].map(key => ({ type: "YES", key })),
  NO: ({ keys }) => [keys, keys - 1].map(key => ({ type: "NO", key })),
  AS_MESSAGE: ({ keys }) => [keys, keys - 1].map(key => ({ type: "AS_MESSAGE", key })),
  PICK: ({ keys }) => [keys, keys - 1].map(key => ({ type: "PICK", key, chat: "1" })),
  HELD_GONE: () => [3, 4].map(held => ({ type: "HELD_GONE", held })),
  HUSH: () => [{ type: "HUSH" }],
  TURNED: () => [],
  ASKING: (_, world) => [
    ...questions.map(question => ({ type: "ASKING" as const, question, anew: false })), { type: "ASKING", question: world.question, anew: true },
  ],
  WORDED: (_, { wording }) => ["another", ...(wording === undefined ? [] : [wording])].flatMap(id => [
    { type: "WORDED" as const, id, words, silent: false }, { type: "WORDED" as const, id, words: long, silent: false }, { type: "WORDED" as const, id, words, silent: true },
  ]),
  NOT_SAID: (_, { aloud }) => ["another", ...(aloud ? [aloud.id] : [])].map(id => ({ type: "NOT_SAID", id })),
  HEARD_OUT: (_, { aloud }) => ["another", ...(aloud ? [aloud.id] : [])].flatMap(id => [true, false].map(sounds => ({ type: "HEARD_OUT" as const, id, sounds }))),
  FADED: () => [{ type: "FADED" }],
  TALKED_OVER: ({ reading }) => reading ? [reading.id, "another"].map(id => ({ type: "TALKED_OVER", id, reading: reading.nth })) : [],
  ANSWER: context => [openId(context), "another"].flatMap(id => id === undefined ? [] : answers.map(([text, unclear]) => ({ type: "ANSWER" as const, id, text, unclear }))),
  CANCEL_SAID: () => [{ type: "CANCEL_SAID", waiting: 0 }, { type: "CANCEL_SAID", turn: running, waiting: 0 }, { type: "CANCEL_SAID", turn: running, why: "misheard", waiting: 0 }],
  CANCEL: () => [{ type: "CANCEL", turn: running, waiting: 2 }],
  KEEP_TURN: () => [{ type: "KEEP_TURN" }],
  CANCEL_OVER: (_, { ending }) => ending ? (["cancelled", "over", "unknown"] as const).map(outcome => ({ type: "CANCEL_OVER", chat, outcome, waiting: 2 })) : [],
};

const kinds = Object.keys(variants) as Kind[];
const due: Partial<Record<Kind, Timer>> = { CUT_OFF_DUE: "cut_off", REOPEN_DUE: "reopening", FADED: "dying_away" };

// heardOut is what is left to be said once one part of it was.
function heardOut(aloud: World["aloud"], id: string): World["aloud"] {
  if (aloud?.id !== id) return aloud;
  return aloud.left > 1 ? { ...aloud, left: aloud.left - 1 } : undefined;
}

function begin(before: World, event: Event): World {
  const world = { ...before, timers: before.timers.filter(timer => timer !== due[event.type]) };
  if ("attempt" in event && event.attempt === world.asked) world.asked = undefined;
  if (event.type === "ASKING") world.question = event.question;
  if (event.type === "WORDED") world.wording = world.wording === event.id ? undefined : world.wording;
  if (event.type === "CANCEL_OVER") world.ending = false;
  // The page fell silent before: there is no call, or the user is answering.
  if (event.type === "WORDED" && event.silent) world.aloud = undefined;
  if (event.type === "NOT_SAID") world.aloud = world.aloud?.id === event.id ? undefined : world.aloud;
  if (event.type === "HEARD_OUT") world.aloud = heardOut(world.aloud, event.id);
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
    case "put_question": return effect.open.aloud ? { ...world, wording: effect.id } : world;
    case "read_question": return { ...world, aloud: { id: effect.id, left: effect.parts.length } };
    // The page is silent before it says anything of another chat, too.
    case "stop_speaking":
    case "turn_to": return { ...world, aloud: undefined };
    case "discard_words":
    case "answer_words":
    // It is asked about anew, as something else.
    case "correct_words": return { ...world, question: undefined };
    default: return world;
  }
}

// follows is what the desk has happen as it carries that out.
function follows(effect: Effect, { question }: World): Event | undefined {
  switch (effect.do) {
    case "turn_to": return { type: "TURNED" };
    case "read_again": return { type: "WORDED", id: effect.id, words: effect.words, silent: false, again: true };
    case "look":
    case "discard_words":
    case "answer_words":
    case "correct_words": return { type: "ASKING", question, anew: false };
    default: return undefined;
  }
}

// known tells the questions apart. One about a command is never asked again once
// it is over, whichever it was, but one about words is when the user is back.
function known({ command }: Context, id: string | undefined) {
  if (id && id === openId({ command })) return "open";
  return id?.startsWith("command") ? undefined : id;
}

// but: what is left out all the same.
const exploreAll = (types: Kind[], but: (event: Event) => boolean = () => false) => explore<Regions, Context, Event, Effect, World>({
  chart: deskChart,
  world: { call: "none", timers: [], following: false },
  // A timer that doesn't run can't go off, and what was asked for is answered once.
  events: ({ context }, world) => types.flatMap((type): Event[] => variants[type](context, world)).filter(event => {
    const timer = due[event.type];
    if (but(event)) return false;
    return timer ? world.timers.includes(timer) : !("attempt" in event) || event.attempt !== context.attempt || world.asked === context.attempt;
  }),
  begin, carryOut, follows,
  // How often a chat was asked for doesn't matter, but whether an answer is due.
  // Nor does it which chat it is.
  key: ({ at, context }, world) => {
    const { attempt, visit, following, recovered, command, question, asked: put, unclear, reading } = context;
    const { asked, wording, aloud, question: _question, ...rest } = world;
    return {
      at, visit: visit && (types.includes("ASKING") || visit), following, recovered, rest, due: asked === attempt, late: asked !== undefined && asked !== attempt,
      command: command && [command.ask.kind, command.aloud], question,
      put: known(context, put), unclear: known(context, unclear), wording: wording !== undefined && wording === put, aloud: aloud?.id === reading?.id,
      doubtful: !!context.doubtfulCancel, reading: [known(context, reading?.id), at.question === "being_read" && reading?.left],
    };
  },
});

// What goes on side by side multiplies, so each part has all of its own events
// happen, and of the others' those that it depends on. A question depends on the
// chat by whether one is open, and on a command by whether that is asked about
// aloud, and is a choice. A command depends on no question, and ending a turn on
// nothing but the chat.
const ofCommands: Kind[] = ["RUN", "MAKE_CHAT", "GO_TO", "FOUND", "YES", "NO", "AS_MESSAGE", "PICK", "HELD_GONE"];
const ofQuestions: Kind[] = ["ASKING", "WORDED", "NOT_SAID", "HEARD_OUT", "FADED", "TALKED_OVER"];
const ofTurns: Kind[] = ["CANCEL_SAID", "CANCEL", "KEEP_TURN", "CANCEL_OVER"];
const ofBoth: Kind[] = ["ASK", "HUSH", "ANSWER"];
const reach = exploreAll(kinds.filter(kind => ![...ofCommands, ...ofQuestions, ...ofTurns, ...ofBoth].includes(kind)));
const commands = exploreAll([...ofCommands, ...ofBoth, "SELECT", "CHAT_OPENED"]);
const asking = exploreAll([...ofQuestions, ...ofBoth, "NO", "SELECT", "LEAVE", "CHAT_OPENED"], event => event.type === "ASK" && event.ask.kind !== "which");
const turns = exploreAll([...ofTurns, "SELECT", "LEAVE", "CHAT_OPENED"]);
const all = [reach, commands, asking, turns];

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

describe("in every state that can be reached", () => {
  it("has every move come up", () => {
    expect(reach.untaken.filter(move => all.every(({ untaken }) => untaken.includes(move)))).toEqual([]);
  });

  it("has a call as long as the link is up or coming up, and never two", () => {
    always(({ at }, { call }) => (call !== "none") === (at.link === "dialling" || at.link === "connected"), reach);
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

  it("reads again only what is still asked", () => {
    whenever(effect => effect.do === "read_again", ({ from, event }) => event.type === "TALKED_OVER" && event.id === openId(from.snapshot.context));
  });

  it("lets only the first reading of a question be stopped", () => {
    whenever(effect => effect.do === "read_again", ({ after }) => !after.context.reading!.stoppable);
  });

  it("asks about ending a turn as long as that is in doubt, and waits for no more than one", () => {
    always(({ at, context }) => at.turn.startsWith("doubtful") === !!context.doubtfulCancel, turns);
    always(({ at }, { ending }) => (at.turn === "cancelling" || at.turn === "doubtful_meanwhile") === !!ending, turns);
  });

  it("ends a turn only at a tap, or at words that leave no doubt", () => {
    whenever(effect => effect.do === "cancel_turn", ({ event }) => event.type === "CANCEL" || (event.type === "CANCEL_SAID" && !event.why), turns.steps);
  });

  it("falls silent before anything else at a spoken cancel", () => {
    const those = turns.steps.filter(({ event }) => event.type === "CANCEL_SAID");
    expect(those.length).toBeGreaterThan(0);
    for (const { effects } of those) expect(effects[0]).toEqual({ do: "stop_speaking" });
  });

  it("asks nothing about a turn once the user has gone elsewhere", () => {
    whenever(effect => effect.do === "turn_to", ({ after }) => !after.context.doubtfulCancel, turns.steps);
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
is taken. "Does" is what the page then carries out, in that order. What isn't
here yet is in \`voice_desk.ts\`.
`;

it("is as the docs have it", async () => {
  const moves = reach.moves.map(({ effects: _effects, ...move }, i) => Object.assign(move, { effects: new Set(all.flatMap(({ moves: those }) => Array.from(those[i].effects))) }));
  await expect(`${intro}\n${describeChart(deskChart, moves)}\n`).toMatchFileSnapshot("../../../../docs/voice_chart.md");
});
