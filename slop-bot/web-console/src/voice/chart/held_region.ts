import { isAboutHeld } from "../command_question";
import { openQuestion } from "../desk";
import { isNews, isNobodys, type HeldWords } from "../held";
import { heldOrder } from "../held_orders";
import { parseCommand } from "../phrases";
import type { Context, DeskCondition, DeskMoves, DeskRegion, DeskSnapshot, Did, Effect, Event, Of } from "./desk_chart";
import { isHandsFree } from "./listening";
import { askedId } from "./question_region";
import { sourcesOf } from "./speech_region";
import { ignored } from "./statechart";

// What an open microphone heard that wasn't sent, as it may not have been meant
// for the agent, and whether somebody who isn't looking is to be told. Unlike a
// question it holds nothing up: the user can send it, or go on talking. What is
// dismissed, left for long or most likely nobody's can still be sent from the
// unsent. All of it is only ever in memory.
//
// They are told once, and not again until they have done something about it.
// Otherwise a television could have it said every few minutes. due: they are, once
// it has been calm for a moment.

type State = "not_told" | "due" | "told";
type Kind = "HOLD" | "ABOUT_HELD" | "SEND_HELD" | "DISMISS_HELD" | "CLEAR_DUE" | "SHOW_HELD" | "REST_HELD" | "ASKED_ELSE" | "CALM" | "STIR" | "NEWS_DUE" | "GONE_ELSEWHERE";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;
type When<T extends Event["type"]> = DeskCondition<T>;

export interface Holding {
  held: readonly HeldWords[];
  unsent: readonly HeldWords[];
  // Counts all there were.
  heldKeys: number;
  // Those that the user is still to be told of.
  news: readonly number[];
  // The page shows all that is held.
  listing: boolean;
  // The user is looking at them, or can't, so none is cleared.
  resting: boolean;
}

export const nothingHeld: Holding = { held: [], unsent: [], heldKeys: 0, news: [], listing: false, resting: false };

// Nobody goes back further than this through what they didn't mean.
const most = 8;
const mostUnsent = 20;

const alreadyGone: Effect = { do: "tell", text: "That one had already gone.", aside: true };
const stopNews: Effect = { do: "stop_timer", timer: "news" };

export const newestHeld = ({ held }: Pick<Context, "held">) => held.at(-1)?.key;

const find = ({ held, unsent }: Context, key: number) => [...held, ...unsent].find(words => words.key === key);
const those = ({ held }: Context, { key, all }: Of<"DISMISS_HELD">) => held.filter(words => words.key === key || (all && words.key < key));

// without leaves some of them out, wherever they go.
function without({ held, news }: Pick<Context, "held" | "news">, some: readonly HeldWords[]) {
  const left = held.filter(words => !some.includes(words));
  return { held: left, news: news.filter(key => left.some(words => words.key === key)) };
}

function putAway(context: Pick<Context, "held" | "news" | "unsent">, some: readonly HeldWords[]) {
  return {
    keep: { ...without(context, some), unsent: [...context.unsent, ...some].slice(-mostUnsent) },
    do: some.map(({ key }): Effect => ({ do: "stop_clearing", key })),
  };
}

const elsewhere: When<"HOLD"> = { name: "said in another chat", holds: ({ visit }, { words }) => words.chat.id !== visit?.id };
const nobodys: When<"HOLD"> = { name: "most likely nobody’s", holds: (_, { words, why }) => isNobodys(words, why) };

const keyed = ({ heldKeys }: Context, { words, why, turn, level }: Of<"HOLD">): HeldWords => ({ ...words, why, level, turn, key: heldKeys + 1 });

const hold = (tells: boolean): Moves<"HOLD"> => [
  { when: elsewhere }, // nobody is there to miss them
  {
    when: nobodys, act: (context, event) => {
      const one = keyed(context, event);
      return { keep: { heldKeys: one.key, unsent: [...context.unsent, one].slice(-mostUnsent) } };
    },
  },
  {
    act: (context, event) => {
      const one = keyed(context, event);
      const held = [...context.held, one];
      const news = tells && isNews(one) ? [...context.news, one.key] : context.news;
      const { keep, do: stops } = putAway({ ...context, held, news }, held.slice(0, -most));
      return {
        keep: { ...keep, heldKeys: one.key },
        do: [
          ...(event.why === "stop" ? [{ do: "stop_speaking" as const }] : []),
          ...(context.resting ? [] : [{ do: "start_clearing" as const, key: one.key }]), ...stops,
        ],
      };
    },
  },
];

const upTo = ({ held }: Context, key: number) => held.filter(words => words.key <= key);
const dismisses = ({ words }: Of<"ABOUT_HELD">) => heldOrder(words.text)?.do === "dismiss";
const isAll = ({ words }: Of<"ABOUT_HELD">) => heldOrder(words.text)?.all === true;
// isWhich is for words that may mean the newest or all of them, where that differs.
const isWhich = (context: Context, { words }: Of<"ABOUT_HELD">) => heldOrder(words.text)?.all === "perhaps" && upTo(context, words.held!).length > 1;

// About what the user knew of as they began to speak, and nothing that came since.
const aboutHeld: Moves<"ABOUT_HELD"> = [
  {
    when: { name: "dismiss", holds: (context, event) => dismisses(event) && !event.unsure && !isWhich(context, event) },
    act: (_, event) => ({ do: [{ do: "dismiss_held", key: event.words.held!, all: isAll(event) }] }),
  },
  { when: { name: "gone by now", holds: ({ held }, { words }) => !held.some(({ key }) => key === words.held) }, act: () => ({ do: [alreadyGone] }) },
  {
    when: { name: "a command is still open", holds: (_context, _event, at) => at.command !== "idle" },
    act: () => ({ do: [{ do: "notice", text: "Something else is still open. Say it again after that." }] }),
  },
  {
    when: { name: "dismiss, perhaps", holds: (_, event) => dismisses(event) },
    act: (context, event) => {
      const key = event.words.held!;
      return { do: [{ do: "ask", said: find(context, key)!, ask: { kind: "clear", held: key, count: isWhich(context, event) || isAll(event) ? upTo(context, key).length : 1 } }] };
    },
  },
  { act: (context, { words }) => ({ do: [{ do: "ask", said: find(context, words.held!)!, ask: { kind: "held", held: words.held! } }] }) },
];

// Not from another chat, where it would do something else.
const isForThere = (context: Context, key: number) => {
  const words = find(context, key);
  return !!words && words.chat.id !== context.visit?.id && !!parseCommand(words.text);
};
export const canSend = (context: Context, key: number) => !!find(context, key) && !isForThere(context, key);

// The user did mean them, also of what is no longer held.
const send = (...stops: Effect[]): Moves<"SEND_HELD"> => [
  {
    when: { name: "for the page, in another chat", holds: (context, { key }) => isForThere(context, key) },
    act: (context, { key }) => {
      const { text, chat } = find(context, key)!;
      return { do: [{ do: "notice", text: `“${text}” is for the page itself, in “${chat.title}”. Go there to send it.` }] };
    },
  },
  {
    when: { name: "still there", holds: (context, { key }) => canSend(context, key) }, to: "not_told",
    act: (context, { key }) => {
      const words = find(context, key)!;
      const { chat, turn, level, why } = words;
      return {
        keep: { ...without(context, [words]), news: [], unsent: context.unsent.filter(one => one !== words) },
        do: [
          { do: "stop_clearing", key }, ...stops, { do: "unlock" }, { do: "notice" },
          ...(why === "distant" && level !== undefined ? [{ do: "take_for_usual" as const, level }] : []),
          { do: "send_anyway", said: { chat, turn }, words: { ...words, doubts: [] } },
        ],
      };
    },
  },
  {},
];

function toldOf(count: number, left: number) {
  if (!count) return alreadyGone;
  return { do: "tell" as const, text: count > 1 ? `${left ? "" : "All "}${count} cleared.` : "Cleared.", aside: true };
}

const dismiss = (...stops: Effect[]): Moves<"DISMISS_HELD"> => [{
  to: "not_told",
  act: (context, event): Did => {
    const some = those(context, event);
    const { keep, do: effects } = putAway(context, some);
    return { keep: { ...keep, news: [] }, do: [...effects, ...stops, ...(event.aloud ? [toldOf(some.length, keep.held.length)] : [])] };
  },
}];

const clear: Moves<"CLEAR_DUE"> = [{ act: (context, event) => putAway(context, context.held.filter(({ key }) => key === event.key)) }];

// All of it stays where it is for as long as the user is looking at it, or can't.
// After that they have the whole time again.
function rest({ held, away, command, resting: before }: Context, listing: boolean, hidden: boolean): Did {
  const resting = listing || away || hidden || isAboutHeld(command);
  return { keep: { listing, resting }, do: resting === before ? [] : held.map(({ key }) => ({ do: resting ? "stop_clearing" : "start_clearing", key })) };
}

const anywhere = {
  ABOUT_HELD: aboutHeld,
  CLEAR_DUE: clear,
  SHOW_HELD: [{ act: (context, { listing, hidden }) => rest(context, listing, hidden) }] satisfies Moves<"SHOW_HELD">,
  REST_HELD: [{ act: (context, { hidden }) => rest(context, context.listing, hidden) }] satisfies Moves<"REST_HELD">,
  GONE_ELSEWHERE: [{ act: context => putAway(context, context.held) }] satisfies Moves<"GONE_ELSEWHERE">,
};

// With nothing on screen, what they ask next shows that they are done with it.
const askedElse = (...stops: Effect[]): Moves<"ASKED_ELSE"> => [
  { when: { name: "something is held", holds: ({ held }) => held.length > 0 } },
  { to: "not_told", act: () => ({ do: stops }) },
];

const newsOf = (count: number) => count > 1 ? `${count} messages weren’t sent.` : "One message wasn’t sent.";

export const held: DeskRegion<State, Kind> = {
  starts: "not_told",
  states: {
    not_told: {
      ...anywhere, HOLD: hold(true), SEND_HELD: send(), DISMISS_HELD: dismiss(), ASKED_ELSE: askedElse(), STIR: ignored, NEWS_DUE: ignored,
      CALM: [{ to: "due", act: () => ({ do: [{ do: "start_timer", timer: "news" }] }) }],
    },
    due: {
      ...anywhere, HOLD: hold(true), SEND_HELD: send(stopNews), DISMISS_HELD: dismiss(stopNews), ASKED_ELSE: askedElse(stopNews), CALM: ignored,
      STIR: [{ to: "not_told", act: () => ({ do: [stopNews] }) }],
      NEWS_DUE: [{
        to: "told",
        act: ({ news }) => ({ keep: { news: [] }, do: [{ do: "say_anew", words: { text: newsOf(news.length), source: "announcement", aside: true, news: true } }] }),
      }],
    },
    told: {
      ...anywhere, HOLD: hold(false), SEND_HELD: send(), DISMISS_HELD: dismiss(), ASKED_ELSE: askedElse(), CALM: ignored, STIR: ignored, NEWS_DUE: ignored,
    },
  },
};

// What isn't in the chart. busy: what the user said is on its way. quiet: it is
// quiet hours.
export interface Around {
  busy: boolean;
  quiet: boolean;
}

// isCalm is whether there is something to tell, and nothing else going on. It is
// looked at whenever something changes, and CALM or STIR says what came of it.
export function isCalm({ at, context }: DeskSnapshot, { busy, quiet }: Around) {
  const isAsking = !!openQuestion(context) || !!context.doubtfulCancel || at.command === "seeking";
  return context.news.length > 0 && at.held !== "told" && isHandsFree(at) && at.microphone !== "hearing" && at.link === "connected" &&
    !context.away && !busy && !quiet && !isAsking && !sourcesOf(context.playing).length;
}

// dismissalIn is for what may answer the open question, but says outright that it
// is about what is held.
export function dismissalIn(context: Context, { id, text }: { id: string; text: string }): Effect | undefined {
  const key = newestHeld(context);
  const order = heldOrder(text);
  if (key === undefined || !order?.plain || order.do !== "dismiss" || isAboutHeld(context.command) || askedId(context) !== id) return undefined;
  return { do: "dismiss_held", key, all: order.all === true };
}
