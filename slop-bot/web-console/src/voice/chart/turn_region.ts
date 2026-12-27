import type { Context, DeskMoves, DeskRegion, Did, Effect, Event, Of } from "./desk_chart";
import { ignored, type Condition } from "./statechart";

// Ending the agent's turn, which can't be taken back: one at a time, and only at
// a tap or at words that leave no doubt. doubtful_meanwhile: another is asked
// about before it is known what became of the first.

type State = "untouched" | "doubtful" | "cancelling" | "doubtful_meanwhile";
type Kind = "CANCEL_SAID" | "CANCEL" | "KEEP_TURN" | "CANCEL_OVER" | "TURNED";
type Moves<T extends Event["type"]> = DeskMoves<State, T>;

const tune: Effect = { do: "tune" };
// What else is asked waits while ending a turn is asked about, and is asked after.
const look: Effect = { do: "look" };
const tell = (text?: string): Effect => ({ do: "notice", text });
// The user knows what became of it, and nothing is in doubt any more.
const settled = (text: string): Effect[] => [tell(text), tune];

const cancel = ({ doubtfulCancel }: Context, { turn, waiting }: Pick<Of<"CANCEL">, "turn" | "waiting">, ...before: Effect[]): Did => ({
  keep: { doubtfulCancel: undefined }, do: [...before, tell(), { do: "cancel_turn", turn, waiting }, ...(doubtfulCancel ? [look] : [])],
});

const noTurn: Condition<Context, Of<"CANCEL_SAID">> = { name: "no turn is running", holds: (_, { turn }) => !turn };
const inDoubt: Condition<Context, Of<"CANCEL_SAID">> = { name: "in doubt", holds: (_, { why }) => !!why };

// said is what the words come to: doubt is where it is asked about. Whatever
// they come to, the page falls silent first.
const said = (doubt: State, certain: Moves<"CANCEL_SAID">[number]): Moves<"CANCEL_SAID"> => [
  { when: noTurn, act: () => ({ do: [{ do: "stop_speaking" }, tell("The agent wasn’t working on anything, so nothing was cancelled.")] }) },
  { when: inDoubt, to: doubt, act: (_, { turn, why }) => ({ keep: { doubtfulCancel: { ...turn!, why: why! } }, do: [{ do: "stop_speaking" }, look] }) },
  certain,
];
const saidFirst = said("doubtful", { to: "cancelling", act: (context, { turn, waiting }) => cancel(context, { turn: turn!, waiting }, { do: "stop_speaking" }) });
const saidMeanwhile = said("doubtful_meanwhile", { act: () => ({ do: [{ do: "stop_speaking" }] }) });

const begin: Moves<"CANCEL"> = [{ to: "cancelling", act: (context, event) => cancel(context, event) }];
const keep = (to: State): Moves<"KEEP_TURN"> => [{ to, act: () => ({ keep: { doubtfulCancel: undefined }, do: [tell("Nothing was cancelled."), look] }) }];
const forget = (to: State): Moves<"TURNED"> => [{ to, act: () => ({ keep: { doubtfulCancel: undefined } }) }];

function became({ outcome, waiting }: Of<"CANCEL_OVER">) {
  if (outcome === "unknown") return "Couldn’t confirm that the turn was cancelled. Check whether the agent is still working, then try again.";
  if (outcome === "over") return "That turn had already ended. Nothing was cancelled.";
  return "The turn was cancelled." + (waiting ? ` What was waiting behind it (${waiting}) was dropped too.` : "");
}

const over = (to: State): Moves<"CANCEL_OVER"> => [{
  to, act: ({ visit }, event) => ({ do: settled((visit?.id === event.chat.id ? "" : `In “${event.chat.title}”: `) + became(event)) }),
}];

export const turn: DeskRegion<State, Kind> = {
  starts: "untouched",
  states: {
    untouched: { CANCEL_SAID: saidFirst, CANCEL: begin, KEEP_TURN: keep("untouched"), CANCEL_OVER: ignored, TURNED: ignored },
    doubtful: { CANCEL_SAID: saidFirst, CANCEL: begin, KEEP_TURN: keep("untouched"), CANCEL_OVER: ignored, TURNED: forget("untouched") },
    cancelling: { CANCEL_SAID: saidMeanwhile, CANCEL: ignored, KEEP_TURN: keep("cancelling"), CANCEL_OVER: over("untouched"), TURNED: ignored },
    doubtful_meanwhile: { CANCEL_SAID: saidMeanwhile, CANCEL: ignored, KEEP_TURN: keep("cancelling"), CANCEL_OVER: over("doubtful"), TURNED: forget("cancelling") },
  },
};
