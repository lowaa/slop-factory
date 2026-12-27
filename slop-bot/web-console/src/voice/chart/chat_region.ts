import type { Context, DeskCondition, DeskMoves, DeskRegion, Effect, Event, Following, Of } from "./desk_chart";
import { ignored, type At, type Condition, type Outcome } from "./statechart";

// The chat that the user is in, and whether it is in reach.

type State = "none" | "opening" | "unreachable" | "missing" | "joining" | "live" | "shaky" | "cut_off" | "gone";
type Kind = "SELECT" | "LEAVE" | "RETRY" | "RETURNED" | "REOPEN_DUE" | "CHAT_OPENED" | "CHAT_REFUSED" | "CHAT_UNREACHABLE" | "FOLLOWING" | "CUT_OFF_DUE";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;

const joined: readonly string[] = ["joining", "live", "shaky", "cut_off", "gone"] satisfies State[];

// isJoined reports whether a chat is open, in reach or not.
export const isJoined = ({ chat: state }: At) => joined.includes(state);

export const isSameChat: DeskCondition<"SELECT"> = { name: "the same chat", holds: ({ visit }, { chat }) => visit?.id === chat };

const stop = (timer: "cut_off" | "reopening"): Effect => ({ do: "stop_timer", timer });

// before: what has to end first, by the state that is left.
function turnTo({ attempt, visit }: Context, chat: string | undefined, made: boolean, before: Effect[]): Outcome<Context, Effect> {
  const next = attempt + 1;
  return {
    keep: { attempt: next, following: "connecting", visit: chat ? { id: chat, arrived: made ? "created" : visit && "switched" } : undefined },
    do: [...before, { do: "turn_to", chat }, ...(chat ? [{ do: "open_chat" as const, chat, attempt: next }] : [])],
  };
}

const toChat = (before: Effect[]): Moves<"SELECT">[number] => ({
  when: { name: "a chat", holds: (_, { chat }) => !!chat }, to: "opening", act: (context, { chat, made }) => turnTo(context, chat, made, before),
});

const goes = (...before: Effect[]): { SELECT: Moves<"SELECT">; LEAVE: Moves<"LEAVE"> } => ({
  SELECT: [
    { when: isSameChat },
    toChat(before),
    { to: "none", act: context => turnTo(context, undefined, false, before) },
  ],
  LEAVE: [{ to: "none", act: context => turnTo(context, undefined, false, before) }],
});

const again = ({ attempt, visit }: Context): Outcome<Context, Effect> => ({
  keep: { attempt: attempt + 1 }, do: [stop("reopening"), { do: "open_chat", chat: visit!.id, attempt: attempt + 1 }],
});

const isLast: Condition<Context, { attempt: number }> = { name: "the last attempt", holds: ({ attempt }, event) => event.attempt === attempt };

const answered: { CHAT_OPENED: Moves<"CHAT_OPENED">; CHAT_REFUSED: Moves<"CHAT_REFUSED">; CHAT_UNREACHABLE: Moves<"CHAT_UNREACHABLE"> } = {
  CHAT_OPENED: [{ when: isLast, to: "joining", act: (_, { opened }) => ({ do: [{ do: "show_chat", opened }] }) }, {}],
  CHAT_REFUSED: [{ when: isLast, to: "missing" }, {}],
  CHAT_UNREACHABLE: [{ when: isLast, to: "unreachable", act: () => ({ do: [{ do: "start_timer", timer: "reopening" }] }) }, {}],
};
const settled = { CHAT_OPENED: ignored, CHAT_REFUSED: ignored, CHAT_UNREACHABLE: ignored } as const;

const says = (status: Following): Condition<Context, Of<"FOLLOWING">> => ({ name: status, holds: (_, event) => event.status === status });
const hears = (keep: Partial<Context> = {}, ...effects: Effect[]) => (_: Context, { status }: Of<"FOLLOWING">) => ({ keep: { ...keep, following: status }, do: effects });

// back: what is to be done once the chat is in reach again. away: what else
// becomes of it when it isn't.
const followed = (back: ReturnType<typeof hears>, away: Moves<"FOLLOWING">[number]): Moves<"FOLLOWING"> => [
  { when: says("live"), to: "live", act: back },
  { when: says("unavailable"), to: "gone", act: back },
  away,
];
const inReach = followed(hears(), { to: "shaky", act: hears({}, { do: "start_timer", timer: "cut_off" }) });

const noProblem = { RETRY: ignored, RETURNED: ignored, REOPEN_DUE: ignored } as const;

export const chat: DeskRegion<State, Kind> = {
  starts: "none",
  states: {
    none: { SELECT: [toChat([]), {}], LEAVE: ignored, ...noProblem, ...settled, FOLLOWING: ignored, CUT_OFF_DUE: ignored },
    opening: { ...goes(), ...noProblem, ...answered, FOLLOWING: ignored, CUT_OFF_DUE: ignored },
    // It tries again by itself, and goes on saying so until one succeeds.
    unreachable: {
      ...goes(stop("reopening")), ...answered,
      RETRY: [{ to: "opening", act: again }],
      RETURNED: [{ act: again }],
      // Out of sight, it tries when the user is back.
      REOPEN_DUE: [{ when: { name: "in sight", holds: (_, { seen }) => seen }, act: again }, {}],
      FOLLOWING: ignored, CUT_OFF_DUE: ignored,
    },
    missing: { ...goes(), ...noProblem, ...settled, RETRY: [{ to: "opening", act: again }], FOLLOWING: ignored, CUT_OFF_DUE: ignored },
    joining: { ...goes({ do: "stop_following" }), ...noProblem, ...settled, FOLLOWING: inReach, CUT_OFF_DUE: ignored },
    live: { ...goes({ do: "stop_following" }), ...noProblem, ...settled, FOLLOWING: inReach, CUT_OFF_DUE: ignored },
    // For a while, what was said meanwhile gets through all the same.
    shaky: {
      ...goes({ do: "stop_following" }, stop("cut_off")), ...noProblem, ...settled,
      FOLLOWING: followed(hears({}, stop("cut_off")), { act: hears() }),
      CUT_OFF_DUE: [{ to: "cut_off", act: () => ({ do: [{ do: "stop_listening" }] }) }],
    },
    cut_off: {
      ...goes({ do: "stop_following" }), ...noProblem, ...settled,
      FOLLOWING: followed(hears({ recovered: true }), { act: hears() }),
      CUT_OFF_DUE: ignored,
    },
    // The daemon has it no more, or this page may not have it.
    gone: { ...goes({ do: "stop_following" }), ...noProblem, ...settled, FOLLOWING: inReach, CUT_OFF_DUE: ignored },
  },
};
