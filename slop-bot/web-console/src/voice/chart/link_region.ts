import type { DeskRegion, Effect, Reason } from "./desk_chart";
import { ignored, type Move } from "./statechart";

// The call to Slop Voice, without which nothing can be said or heard. A call is
// for the button or hands-free, so going from one to the other takes a new one.

type State = "closed" | "dialling" | "connected" | "lost";
type Kind = "PRESS" | "HANDS_FREE_ON" | "HANDS_FREE_OFF" | "REDIAL" | "LINK_OPENED" | "LINK_LOST" | "LEAVE";

const forButton = (reason: Reason): Effect => ({ do: "call", reason, mode: "push_to_talk" });

const press = [{ act: () => ({ keep: { recovered: false } }) }];
const pressToCall = [{ to: "dialling" as const, act: () => ({ keep: { recovered: false }, do: [forButton("recovery")] }) }];

const handsFree = (reason: Reason) => [{
  to: "dialling" as const,
  act: () => ({ keep: { recovered: false }, do: [{ do: "hang_up" as const }, { do: "call" as const, reason, mode: "hands_free" as const }] }),
}];

const redial = [{ to: "dialling" as const, act: (_: unknown, { reason }: { reason: Reason }) => ({ do: [forButton(reason)] }) }];

const backToButton: Move<State, unknown, { stays: boolean }, Effect>[] = [
  { when: { name: "the page stays", holds: (_, { stays }) => stays }, to: "dialling", act: () => ({ do: [{ do: "hang_up" }, forButton("first")] }) },
  { to: "closed", act: () => ({ do: [{ do: "hang_up" }] }) },
];

const lose = [{ to: "lost" as const, act: (_: unknown, { failed }: { failed: boolean }) => ({ keep: { recovered: false }, do: [{ do: "mourn_call" as const, failed }] }) }];

const leave = [{ to: "closed" as const, act: () => ({ keep: { recovered: false }, do: [{ do: "hang_up" as const }, { do: "let_go_of_speaker" as const }] }) }];

export const link: DeskRegion<State, Kind> = {
  starts: "closed",
  states: {
    closed: {
      PRESS: pressToCall, HANDS_FREE_ON: handsFree("first"), REDIAL: redial, LEAVE: leave,
      HANDS_FREE_OFF: ignored, LINK_OPENED: ignored, LINK_LOST: ignored,
    },
    dialling: {
      PRESS: press, HANDS_FREE_ON: handsFree("first"), HANDS_FREE_OFF: backToButton, LINK_LOST: lose, LEAVE: leave,
      LINK_OPENED: [
        {
          when: { name: "all is back, and the user isn’t talking", holds: (_, { reason }, at) => reason === "recovery" && at.microphone === "idle" }, to: "connected",
          act: (_, { reason }) => ({ keep: { recovered: true }, do: [{ do: "use_call", reason }] }),
        },
        { to: "connected", act: (_, { reason }) => ({ do: [{ do: "use_call", reason }] }) },
      ],
      REDIAL: ignored,
    },
    connected: {
      PRESS: press, HANDS_FREE_ON: handsFree("first"), HANDS_FREE_OFF: backToButton, LINK_LOST: lose, LEAVE: leave,
      REDIAL: ignored, LINK_OPENED: ignored,
    },
    lost: {
      PRESS: pressToCall, HANDS_FREE_ON: handsFree("recovery"), REDIAL: redial, LEAVE: leave,
      HANDS_FREE_OFF: ignored, LINK_OPENED: ignored, LINK_LOST: ignored,
    },
  },
};
