import type { SpeechClass } from "@slop-factory/voice";
import { openQuestion } from "../desk";
import type { Aloud } from "../echo";
import { identityOf } from "../questions";
import type { Words } from "../spoken_request";
import type { At } from "./statechart";
import { ignored } from "./statechart";
import type { Context, DeskMoves, DeskRegion, Did, Effect, Event, Of } from "./desk_chart";

// What is read aloud: now, once the user has let go of the button, or never.
// preparing: progress is on its way, which may well turn out to be nothing to say.

type State = "silent" | "preparing" | "saying";
type Kind = "SAY" | "ASKING" | "PREPARED" | "PLAYED" | "RELEASED" | "STOP_SPEAKING" | "QUIET" | "OVERTAKEN" | "GOES_ON" | "SAY_HELD" | "ANSWERED_BEFORE" | "LEFT" | "HUNG_UP" | "TURNED";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;
type Act<T extends Event["type"]> = (context: Context, event: Of<T>) => Did;

// Playing is what the player has, in the order it is said.
export interface Playing {
  key: number;
  words: Words;
  // Whether it may turn out to be a milestone.
  milestone: boolean;
  // Known just before it is heard.
  prepared?: SpeechClass;
}

export interface Speech {
  playing: readonly Playing[];
  // Counts what was given to the player.
  said: number;
  // What came to be read aloud while the user was talking.
  unsaid: readonly Words[];
  // What was to be said of a request that the user hadn't done with yet. It is said
  // once all of it was sent.
  heldBack: readonly Words[];
  // The messages read aloud, the latest last, and those that should have been.
  told: readonly string[];
  unspoken: readonly string[];
  // The last that an agent said it is doing, if that came too soon after the one before.
  untold?: Words;
  // When a milestone was last said, and what the page said last and when that
  // ended. Times are the events' own.
  milestoneAt: number;
  lastAloud?: Aloud & { at: number };
}

export const nothingSaid: Speech = { playing: [], said: 0, unsaid: [], heldBack: [], told: [], unspoken: [], milestoneAt: -Infinity };

// With "some" progress, there is a milestone at most this often.
const MILESTONE_EVERY_MS = 60_000;

const unread = "Couldn’t read the reply aloud. It’s on screen.";
const outputFailures: Record<string, string> = {
  consent_needed: "The reply wasn’t read aloud, as you haven’t allowed a service that it needs. It’s on screen.",
  no_such_profile: "The reply wasn’t read aloud, as Slop Voice no longer offers the speaking service you chose. It’s on screen.",
};

// sourcesOf is what is being heard, or is sure to be.
export const sourcesOf = (playing: readonly Playing[]) =>
  playing.flatMap(({ words: { source }, prepared }) => source === "progress" && (!prepared || prepared === "none") ? [] : [source]);

const isHeard = (playing: readonly Playing[]) => sourcesOf(playing).length > 0;

const without = (all: readonly string[], one: string | undefined) => all.filter(other => other !== one);
const withLast = (all: readonly string[], one: string) => [...without(all, one), one];
const silences = (all: readonly Words[]): Effect[] => all.flatMap(({ turn }) => turn ? [{ do: "turn_silent", turn }] : []);
const stops = (all: readonly Playing[]): Effect[] => all.map(({ key }) => ({ do: "stop", key }));
// The microphone listens otherwise while something is heard.
const tuned = (before: readonly Playing[], after: readonly Playing[]): Effect[] => isHeard(before) === isHeard(after) ? [] : [{ do: "tune" }];

const left = (unspoken: readonly string[], message: string | undefined) => message && !unspoken.includes(message) ? [...unspoken, message] : unspoken;

// isDue reports whether a milestone may be said. One at a time, as each is out of
// date by the next.
export function isDue({ playing, milestoneAt }: Pick<Context, "playing" | "milestoneAt">, { progress, at }: Pick<Of<"SAY">, "progress" | "at">) {
  if (progress === "important" || playing.some(({ milestone }) => milestone)) return false;
  return progress === "all" || at - milestoneAt >= MILESTONE_EVERY_MS;
}

function say(context: Context, all: readonly Words[], event: Pick<Of<"SAY">, "progress" | "at">): Did {
  const { milestoneAt } = context;
  const playing = [...context.playing];
  let { said, told, unspoken, untold } = context;
  const effects: Effect[] = [];
  for (const words of all) {
    const { source, late, message } = words;
    const milestone = source === "progress" && !late && isDue({ playing, milestoneAt }, event);
    if (source === "progress") untold = milestone || late ? undefined : words;
    said++;
    playing.push({ key: said, words, milestone });
    if (message) [told, unspoken] = [withLast(told, message), without(unspoken, message)];
    effects.push({ do: "say", key: said, words, noMilestone: source === "progress" && !milestone });
  }
  return { keep: { playing, said, told, unspoken, untold }, do: [...effects, ...tuned(context.playing, playing)] };
}

// leave is for words that nobody can hear, as there is no call.
function leave({ unspoken: before }: Context, all: readonly Words[]): Did {
  const replies = all.filter(({ source }) => source === "reply");
  const unspoken = replies.reduce<readonly string[]>((those, { message }) => left(those, message), before);
  return { keep: { unspoken }, do: [...silences(all), ...(replies.length ? [{ do: "notice" as const, text: unread }] : [])] };
}

// drop is what of the unsaid isn't wanted any more.
function drop({ unsaid }: Context, unwanted: (words: Words) => boolean = () => true): { keep: Pick<Context, "unsaid">; do: Effect[] } {
  return { keep: { unsaid: unsaid.filter(words => !unwanted(words)) }, do: silences(unsaid.filter(unwanted)) };
}

const isConnected = (at: At) => at.link === "connected";

// leads has an act lead to where what is playing then belongs, of the states that
// it can.
function leads<T extends Event["type"]>(act: Act<T>, ...to: [...State[], State]): Moves<T> {
  const belongs = (context: Context, event: Of<T>): State => {
    const playing = act(context, event).keep?.playing ?? context.playing;
    return isHeard(playing) ? "saying" : playing.length ? "preparing" : "silent";
  };
  const last = to.at(-1)!;
  return [
    ...to.slice(0, -1).map(state => ({ to: state, act, when: { name: leftWith[state], holds: (context: Context, event: Of<T>) => belongs(context, event) === state } })),
    { to: last, act },
  ];
}

const leftWith: Record<State, string> = { saying: "something is heard then", preparing: "only progress is left then", silent: "nothing is left then" };

// unsaidThen does something with all that waits, which then doesn't any more.
function unsaidThen(context: Context, act: (all: readonly Words[]) => Did): Did {
  const { keep, do: effects } = act(context.unsaid);
  return { keep: { ...keep, unsaid: [] }, do: effects };
}

// mayBeMore reports whether there may be more to a request than what an answer to
// it is about.
const mayBeMore = ({ asked }: Context, { unsent }: { unsent: boolean }) => !!asked?.saying || unsent;

const later: Moves<"SAY"> = [
  {
    when: {
      name: "there may be more to what it answers",
      holds: (context, event) => !!event.words.request && event.words.request === context.asked?.request && event.words.source !== "announcement" && mayBeMore(context, event),
    },
    act: ({ heldBack }, { words }) => ({ keep: { heldBack: [...heldBack, words] } }),
  },
  { when: { name: "quiet hours", holds: (_, { quiet, words }) => quiet && !words.wanted }, act: (_, { words }) => ({ do: silences([words]) }) },
  { when: { name: "the button is held", holds: (_context, _event, at) => at.microphone === "holding" }, act: ({ unsaid }, { words }) => ({ keep: { unsaid: [...unsaid, { ...words, heldUp: true }] } }) },
];
// While something is playing, there is a call.
const never: Moves<"SAY"> = [{ when: { name: "no call", holds: (_context, _event, at) => !isConnected(at) }, act: (context, { words }) => leave(context, [words]) }];
const now = (...to: [...State[], State]): Moves<"SAY"> => leads((context, event) => say(context, [event.words], event), ...to);

const released = (...to: [...State[], State]): Moves<"RELEASED"> => [
  { when: { name: "nothing waits", holds: ({ unsaid }) => !unsaid.length } },
  { when: { name: "no call", holds: (_context, _event, at) => !isConnected(at) }, act: context => unsaidThen(context, all => leave(context, all)) },
  ...leads<"RELEASED">((context, event) => unsaidThen(context, all => say(context, all, event)), ...to),
];

const prepared: Act<"PREPARED"> = ({ playing: before, milestoneAt, untold }, { key, class: is, at }) => {
  const about = before.find(one => one.key === key);
  if (!about) return {};
  const playing = before.map(one => one.key === key ? { ...one, prepared: is } : one);
  return { keep: { playing, milestoneAt: is === "milestone" ? at : milestoneAt, untold: is !== "none" && about.words === untold ? undefined : untold }, do: tuned(before, playing) };
};

// played is for what was said to its end, stopped, talked over or never heard.
const played: Act<"PLAYED"> = ({ playing: before, told, unspoken }, { key, reason, failure, declined, at }) => {
  const words = before.find(one => one.key === key)?.words;
  const failed = reason === "failed";
  if (!words) return { do: failed ? [{ do: "look_again" }] : [] };
  const playing = before.filter(one => one.key !== key);
  const effects: Effect[] = [...silences([words]), ...tuned(before, playing)];
  // Not heard, it won't be any more either.
  if (words.source !== "progress") effects.push({ do: "answered_aloud", words });
  // The user talked over it, so it is dropped or read again.
  if (words.question && reason !== "interrupted") effects.push({ do: "heard_out", id: words.question });
  if (failed) effects.push({ do: "look_again" });
  const keep = { playing, lastAloud: { ...words, at } };
  // The page's own words are on screen as it is.
  if (!failed || words.source !== "reply") return { keep, do: effects };
  // Whoever chose to go without doesn't need telling each time.
  const tell = failure !== "consent_needed" || !declined || words.wanted;
  if (tell) effects.push({ do: "notice", text: outputFailures[failure] ?? unread });
  return { keep: { ...keep, told: without(told, words.message), unspoken: tell ? left(unspoken, words.message) : unspoken }, do: effects };
};

// takenBack is what was to be said of a request that the user goes on with. A
// question about it is asked anew of the whole, and words to fill a silence are
// in the way of whatever the user says.
const takenBack: Act<"GOES_ON"> = ({ playing: before, told, heldBack }, { request }) => {
  const those = before.filter(({ words }) => words.filler || words.request === request);
  const playing = before.filter(one => !those.includes(one));
  const back = those.flatMap(({ words }) => words.source === "announcement" ? [] : [words]);
  return {
    keep: { playing, heldBack: [...heldBack, ...back], told: told.filter(message => !back.some(words => words.message === message)) },
    do: [...stops(those), ...tuned(before, playing)],
  };
};

// overtaken is progress that nobody has heard yet, now that there is a reply.
// What must be heard is said all the same, before it. The words to fill a silence
// finish if they have begun, so that they aren't cut off in the middle.
const overtaken: Act<"OVERTAKEN"> = ({ unsaid, playing }) => ({
  keep: { unsaid: unsaid.map(words => Object.assign({}, words, { late: true })), untold: undefined },
  do: playing.flatMap(({ key, words, milestone, prepared: is }, i): Effect[] => {
    // The first is what is being heard, once it is prepared.
    if (words.filler) return is ? [] : [{ do: "stop", key }];
    if (!milestone || (is && (is !== "milestone" || i === 0))) return [];
    return [{ do: "stop", key }, ...(is ? [] : [{ do: "say_anew" as const, words: { ...words, late: true } }])];
  }),
});

const sayHeld: Moves<"SAY_HELD"> = [
  { when: { name: "nothing is held back", holds: ({ heldBack }) => !heldBack.length } },
  { when: { name: "there may still be more", holds: mayBeMore } },
  {
    act: ({ heldBack }) => {
      const answered = heldBack.some(({ source }) => source === "reply");
      return { keep: { heldBack: [] }, do: heldBack.map(words => ({ do: "say_anew", words: { ...words, late: words.source === "progress" && answered } })) };
    },
  },
];

// onScreen is what was held back being left there.
export const onScreen = ({ heldBack, unspoken }: Context): { keep: Pick<Context, "heldBack" | "unspoken">; do: Effect[] } =>
  ({ keep: { heldBack: [], unspoken: heldBack.reduce<readonly string[]>((those, { message }) => left(those, message), unspoken) }, do: silences(heldBack) });

// What is playing ends once the player says so, as it does at any other time.
const stopped: Act<"STOP_SPEAKING"> = context => {
  const { keep, do: effects } = drop(context);
  const held = onScreen(context);
  return { keep: { ...keep, ...held.keep }, do: [...effects, ...held.do, ...stops(context.playing)] };
};

const hushed: Act<"QUIET"> = context => {
  const { keep, do: effects } = drop(context, ({ wanted }) => !wanted);
  return { keep, do: [...effects, ...stops(context.playing.filter(({ words }) => !words.wanted))] };
};

// overAndDone drops a question that is no longer open, but nothing else:
// a "yes" to one that was answered on screen would answer the next.
const overAndDone: Act<"ASKING"> = (context, { question }) => {
  const { command, doubtfulCancel } = context;
  const open = identityOf(openQuestion({ command, question, doubtfulCancel }));
  const isOver = (words: Words) => words.question !== undefined && words.question !== open;
  const { keep, do: effects } = drop(context, isOver);
  return { keep, do: [...effects, ...stops(context.playing.filter(({ words }) => isOver(words)))] };
};

const unheard: Act<"LEFT"> = ({ unspoken }, { message, turn, notice }) => ({
  keep: { unspoken: left(unspoken, message) },
  do: [...(turn ? [{ do: "turn_silent" as const, turn }] : []), ...(notice ? [{ do: "notice" as const, text: notice }] : [])],
});

const hungUp: Act<"HUNG_UP"> = context => {
  const { keep, do: effects } = drop(context);
  return { keep: { ...keep, playing: [] }, do: [...effects, ...silences(context.playing.map(({ words }) => words))] };
};

const anywhere = {
  STOP_SPEAKING: [{ act: stopped }] satisfies Moves<"STOP_SPEAKING">,
  QUIET: [{ act: hushed }] satisfies Moves<"QUIET">,
  ASKING: [{ act: overAndDone }] satisfies Moves<"ASKING">,
  OVERTAKEN: [{ act: overtaken }] satisfies Moves<"OVERTAKEN">,
  SAY_HELD: sayHeld,
  ANSWERED_BEFORE: [
    { when: { name: "another request", holds: ({ asked }, { request }) => asked?.request !== request } }, { act: onScreen },
  ] satisfies Moves<"ANSWERED_BEFORE">,
  LEFT: [{ act: unheard }] satisfies Moves<"LEFT">,
  HUNG_UP: [{ to: "silent", act: hungUp }] satisfies Moves<"HUNG_UP">,
  TURNED: [{ act: () => ({ keep: { told: [], unspoken: [], untold: undefined, milestoneAt: -Infinity } }) }] satisfies Moves<"TURNED">,
};

export const speech: DeskRegion<State, Kind> = {
  starts: "silent",
  states: {
    silent: {
      ...anywhere, SAY: [...later, ...never, ...now("preparing", "saying")], RELEASED: released("preparing", "saying"),
      PREPARED: ignored, PLAYED: [{ act: played }], GOES_ON: ignored,
    },
    preparing: {
      ...anywhere, SAY: [...later, ...now("preparing", "saying")], RELEASED: released("preparing", "saying"),
      PREPARED: leads(prepared, "saying", "preparing"), PLAYED: leads(played, "preparing", "silent"), GOES_ON: leads(takenBack, "preparing", "silent"),
    },
    saying: {
      ...anywhere, SAY: [...later, ...now("saying")], RELEASED: released("saying"),
      PREPARED: [{ act: prepared }], PLAYED: leads(played, "saying", "preparing", "silent"), GOES_ON: leads(takenBack, "saying", "preparing", "silent"),
    },
  },
};
