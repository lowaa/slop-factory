import type { Words } from "../spoken_request";
import { fillers } from "../wording";
import type { Context, DeskRegion, Effect, Of } from "./desk_chart";
import { isDue } from "./speech_region";
import { ignored, type At, type Condition, type Move, type Outcome } from "./statechart";

// What the user hears while there is no answer to what they said: a tone once it
// was sent, and a few words now and then, as long as it is true that the agent is
// on it. It never guesses how long an answer will take.

type State = "idle" | "waiting";
type Kind = "REQUEST_SENT" | "WORDS_DUE" | "PLAYED" | "CANCEL_OVER" | "STOP_SPEAKING" | "QUIET" | "HUNG_UP";
type Did = Outcome<Context, Effect>;
type Moves<T extends Kind> = Move<State, Context, Of<T>, Effect>[];
type When<T extends Kind> = Condition<Context, Of<T>>;

// How the agent stands to what it was sent. unknown: nothing says that it has it.
export type Standing = "running" | "queued" | "over" | "unknown";

export interface Waiting {
  // The last prompt that was said, for whose answer the user waits.
  sent?: string;
  // Which words are due next. The more there were, the longer until the next.
  nth: number;
  // Counts what was sent, so that the words differ from one to the next.
  requests: number;
}

export const nothingSent: Waiting = { nth: 0, requests: 0 };

const start = (nth: number): Effect => ({ do: "start_timer", timer: "words", nth });
const stop: Effect = { do: "stop_timer", timer: "words" };

const again = (nth: number): Did => ({ keep: { nth }, do: [start(nth)] });
const enough = [{ to: "idle" as const, act: (): Did => ({ do: [stop] }) }];

const wait = (...tone: Effect[]) => ({ requests }: Context, { turn }: Of<"REQUEST_SENT">): Did =>
  // What the agent said until now was of something else, maybe cancelled since.
  ({ keep: { sent: turn, nth: 0, requests: requests + 1, untold: undefined }, do: [...tone, start(0)] });

const sent = (before: Effect[]): Moves<"REQUEST_SENT"> => [
  { when: { name: "no call, or not wanted", holds: (_, { wanted }, at) => !wanted || at.link !== "connected" }, to: "idle", act: () => ({ do: before }) },
  // The tone would be in the way, and they know already.
  { when: { name: "somebody is talking", holds: ({ playing }, { talking }) => talking || playing.length > 0 }, to: "waiting", act: wait() },
  { to: "waiting", act: wait({ do: "tone" }) },
];

const isAsked = (at: At) => at.question !== "none" || at.command !== "idle" || at.turn.startsWith("doubtful");

const untrue: When<"WORDS_DUE"> = {
  name: "it isn’t so any more", holds: ({ nth }, { wanted, standing }) => !wanted || standing === "over" || (standing === "unknown" && nth > 0),
};
const inTheWay: When<"WORDS_DUE"> = {
  name: "it isn’t the moment", holds: ({ playing }, { busy }, at) => busy || playing.length > 0 || isAsked(at) || at.chat !== "live",
};
// The page may be told a little late, but then it has to be.
const unseen: When<"WORDS_DUE"> = { name: "the agent may not have it yet", holds: (_, { standing }) => standing === "unknown" };
const hasNews: When<"WORDS_DUE"> = { name: "it said what it does", holds: (context, event) => context.nth > 0 && !!context.untold && isDue(context, event) };

const say = (words: Words, { nth }: Context): Did => ({ keep: { nth: nth + 1 }, do: [{ do: "say_anew", words }, start(nth + 1)] });

function fill(context: Context, { standing }: Of<"WORDS_DUE">): Did {
  const { nth, requests } = context;
  return say({ text: fillers({ queued: standing === "queued", first: nth === 0, turn: nth + requests }), source: "announcement", filler: true }, context);
}

const due: Moves<"WORDS_DUE"> = [
  { when: untrue, to: "idle" },
  { when: inTheWay, act: ({ nth }) => again(nth) },
  { when: unseen, act: ({ nth }) => again(nth + 1) },
  { when: hasNews, act: context => {
    const { keep, do: effects } = say(context.untold!, context);
    // It may turn out to be nothing to say, and then isn't tried again.
    return { keep: { ...keep, untold: undefined }, do: effects };
  } },
  { act: fill },
];

// Something else that the user heard to its end is as good as these words.
const heardMore: When<"PLAYED"> = {
  name: "the user heard something", holds: ({ playing }, { key, reason }) => {
    const one = playing.find(other => other.key === key);
    return !!one && reason === "finished" && !one.words.filler && (one.words.source !== "progress" || (!!one.prepared && one.prepared !== "none"));
  },
};

export const waiting: DeskRegion<State, Kind> = {
  starts: "idle",
  states: {
    idle: {
      REQUEST_SENT: sent([]), WORDS_DUE: ignored, PLAYED: ignored, CANCEL_OVER: ignored, STOP_SPEAKING: ignored, QUIET: ignored, HUNG_UP: ignored,
    },
    waiting: {
      REQUEST_SENT: sent([stop]), WORDS_DUE: due,
      PLAYED: [{ when: heardMore, act: ({ nth }) => again(Math.max(1, nth)) }, {}],
      CANCEL_OVER: [{ when: { name: "it was cancelled here", holds: ({ visit }, { chat, outcome }) => outcome === "cancelled" && chat.id === visit?.id }, ...enough[0] }, {}],
      // Whoever wants silence has it until they ask for something else. Another chat
      // begins with it, too.
      STOP_SPEAKING: enough, QUIET: enough, HUNG_UP: enough,
    },
  },
};
