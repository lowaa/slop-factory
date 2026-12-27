import type { Mode, OpenReason } from "@slop-factory/voice";
import type { DeskState } from "../desk";
import type { FollowEvent, Snapshot as Opened } from "../voice_chat";
import { chat } from "./chat_region";
import { link } from "./link_region";
import { Statechart, type Region, type Snapshot } from "./statechart";

// What the Voice page is doing. What isn't in it yet is in voice_desk.ts.

export type Following = Extract<FollowEvent, { kind: "status" }>["status"];
export type Reason = Exclude<OpenReason, "renewal">;
export type Timer = "cut_off" | "reopening";

// Replaced at each selection, as the same chat may be opened again before it
// answered the first time.
export interface Visit {
  id: string;
  // How the user came to it, if it isn't the first.
  arrived?: "switched" | "created";
}

export interface Context {
  visit?: Visit;
  // Counts how often a chat was asked for. Only the last one's answer counts.
  attempt: number;
  // What the chat's connection last said of itself.
  following: Following;
  // What had gone is back, but for the microphone, until the next press.
  recovered: boolean;
}

export type Event =
  | { type: "PRESS" }
  | { type: "HANDS_FREE_ON" }
  // stays: the page is still shown.
  | { type: "HANDS_FREE_OFF"; stays: boolean }
  // A call is wanted, and it is time to make it.
  | { type: "REDIAL"; reason: Reason }
  // idle: the user isn't talking, nor hands-free.
  | { type: "LINK_OPENED"; reason: Reason; idle: boolean }
  // failed: trying again at once won't help.
  | { type: "LINK_LOST"; failed: boolean }
  | { type: "LEAVE" }
  // made: the page has just made that chat.
  | { type: "SELECT"; chat?: string; made: boolean }
  | { type: "RETRY" }
  // The user is back at the page, or the network is.
  | { type: "RETURNED" }
  // seen: the page is in sight.
  | { type: "REOPEN_DUE"; seen: boolean }
  | { type: "CHAT_OPENED"; attempt: number; opened: Opened }
  | { type: "CHAT_REFUSED"; attempt: number }
  | { type: "CHAT_UNREACHABLE"; attempt: number }
  | { type: "FOLLOWING"; status: Following }
  | { type: "CUT_OFF_DUE" };

export type Effect =
  | { do: "call"; reason: Reason; mode: Mode }
  | { do: "hang_up" }
  | { do: "let_go_of_speaker" }
  | { do: "use_call"; reason: Reason }
  | { do: "mourn_call"; failed: boolean }
  | { do: "start_timer" | "stop_timer"; timer: Timer }
  | { do: "stop_following" }
  // Leaves all that belonged to the chat before.
  | { do: "turn_to"; chat?: string }
  | { do: "open_chat"; chat: string; attempt: number }
  | { do: "show_chat"; opened: Opened }
  // Nobody is there to talk to.
  | { do: "stop_listening" };

export type DeskRegion<S extends string, K extends Event["type"]> = Region<S, K, Context, Event, Effect>;

const regions = { link, chat };

export const deskChart = new Statechart<typeof regions, Context, Event, Effect>({
  regions, context: { attempt: 0, following: "connecting", recovered: false },
});

export type DeskSnapshot = Snapshot<typeof regions, Context>;

const voices = { closed: "closed", dialling: "opening", connected: "open", lost: "lost" } as const;

export type Shown = Pick<DeskState, "voice" | "recovered" | "problem" | "following" | "cutOff">;

// shownOf is what the page is told of it.
export function shownOf({ at, context }: DeskSnapshot): Shown {
  return {
    voice: voices[at.link],
    recovered: context.recovered,
    problem: at.chat === "missing" || at.chat === "unreachable" ? at.chat : undefined,
    following: context.following,
    cutOff: at.chat === "cut_off",
  };
}
