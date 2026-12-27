import type { Mode, OpenReason, ProgressFrequency, SpeechClass } from "@slop-factory/voice";
import type { CancelDoubt, DeskState, Turn } from "../desk";
import type { Ask, CommandQuestion } from "../command_question";
import type { ChatName, Question, Utterance } from "../outbox";
import type { Command } from "../phrases";
import type { Open } from "../questions";
import type { SpokenRequest, Words } from "../spoken_request";
import type { Work } from "../switchboard";
import type { FollowEvent, Snapshot as Opened } from "../voice_chat";
import { chat } from "./chat_region";
import { command } from "./command_region";
import { link } from "./link_region";
import { question } from "./question_region";
import { nothingSaid, sourcesOf, speech, type Speech } from "./speech_region";
import { Statechart, type Region, type Snapshot } from "./statechart";
import { turn } from "./turn_region";
import { nothingSent, waiting, type Standing, type Waiting } from "./waiting_region";

// What the Voice page is doing. What isn't in it yet is in voice_desk.ts.

export type Following = Extract<FollowEvent, { kind: "status" }>["status"];
export type Reason = Exclude<OpenReason, "renewal">;
export type Timer = "cut_off" | "reopening" | "dying_away" | "words";

// Replaced at each selection, as the same chat may be opened again before it
// answered the first time.
export interface Visit {
  id: string;
  // How the user came to it, if it isn't the first.
  arrived?: "switched" | "created";
}

// A question on its way through the speaker.
export interface Reading {
  id: string;
  words: Words;
  // Tells one reading of a question from the next.
  nth: number;
  // The parts of it still to be heard.
  left: number;
  // "Stop" said over it drops the question.
  stoppable: boolean;
}

export interface Context extends Speech, Waiting {
  visit?: Visit;
  // Counts how often a chat was asked for. Only the last one's answer counts.
  attempt: number;
  // What the chat's connection last said of itself.
  following: Following;
  // What had gone is back, but for the microphone, until the next press.
  recovered: boolean;
  // What is asked about a command to the page. It comes before the other.
  command?: CommandQuestion;
  // Counts what was asked about commands.
  keys: number;
  // Counts what was looked for. Only the last one's findings count.
  job: number;
  // What is asked about something to send, as the outbox has it.
  question?: Question;
  // By its identity: the one that was put to the user last, and the one that was
  // answered unclearly.
  asked?: string;
  unclear?: string;
  // The last there was.
  reading?: Reading;
  // A spoken cancellation to ask about first.
  doubtfulCancel?: Turn & { why: CancelDoubt };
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
  | { type: "CUT_OFF_DUE" }
  // The user told the page to do something, or taps for a new chat.
  | { type: "RUN"; command: Command; said: Utterance }
  | { type: "MAKE_CHAT" }
  // What was said has to be asked about first.
  | { type: "ASK"; said: Utterance; ask: Ask }
  | { type: "GO_TO"; chat: string; made: boolean }
  // A search is over. problem: what went wrong, if anything did.
  | { type: "FOUND"; job: number; problem?: string }
  // Taps on what is asked about a command.
  | { type: "YES"; key: number }
  | { type: "NO"; key: number }
  | { type: "AS_MESSAGE"; key: number }
  | { type: "PICK"; key: number; chat: string }
  // What was held back was sent or dismissed.
  | { type: "HELD_GONE"; held: number }
  // Whoever comes back later may not know what was asked.
  | { type: "HUSH" }
  // All that belonged to the chat before is gone.
  | { type: "TURNED" }
  // Something may be asked now that wasn't. anew: the user has just come to
  // the chat, and hears it again.
  | { type: "ASKING"; question?: Question; anew: boolean }
  // How a question is to be read out, if it is. again: it was, but not to its end.
  | { type: "WORDED"; id: string; words: Words; silent: boolean; again?: boolean }
  | { type: "NOT_SAID"; id: string }
  // One part of it was. sounds: the device isn't silent yet.
  | { type: "HEARD_OUT"; id: string; sounds: boolean }
  | { type: "FADED" }
  // What was said over a question came to nothing. reading: which one of it.
  | { type: "TALKED_OVER"; id: string; reading: number }
  // An answer by voice.
  | { type: "ANSWER"; id: string; text: string; unclear: boolean }
  // The user told the page to end the turn that ran as they spoke, if one did.
  // why: what speaks against it. waiting: how many prompts are behind it.
  | { type: "CANCEL_SAID"; turn?: Turn; why?: CancelDoubt; waiting: number }
  | { type: "CANCEL"; turn: Turn; waiting: number }
  | { type: "KEEP_TURN" }
  // over: it had ended by itself.
  | { type: "CANCEL_OVER"; chat: ChatName; outcome: "cancelled" | "over" | "unknown"; waiting: number }
  // Something is to be read aloud. quiet: only what is asked for is. button: the
  // user holds it to talk. at: when this is, as in all that follow.
  | { type: "SAY"; words: Words; quiet: boolean; button: boolean; progress: ProgressFrequency; at: number }
  // The user has let go of the button, or lost the call as they held it.
  | { type: "RELEASED"; progress: ProgressFrequency; at: number }
  // What was given to the player is about to be heard, unless it is nothing.
  | { type: "PREPARED"; key: number; class: SpeechClass; at: number }
  // declined: the user chose to go without a service.
  | { type: "PLAYED"; key: number; reason: string; failure: string; declined: boolean; at: number }
  | { type: "STOP_SPEAKING" }
  // Quiet hours begin.
  | { type: "QUIET" }
  // There is a reply, so progress is out of date.
  | { type: "OVERTAKEN" }
  // The user goes on with a request.
  | { type: "TAKEN_BACK"; request: SpokenRequest }
  // A reply that nobody will hear.
  | { type: "LEFT"; message?: string; turn?: string; notice?: string }
  // What the user said has gone to the agent, as that turn. wanted: they want to
  // hear so. talking: they are at it again.
  | { type: "REQUEST_SENT"; turn: string; wanted: boolean; talking: boolean }
  // There was no answer for a while. busy: the user is talking, or what they
  // said is on its way.
  | { type: "WORDS_DUE"; wanted: boolean; busy: boolean; standing: Standing; progress: ProgressFrequency; at: number }
  // The call is over, and all that it was saying.
  | { type: "HUNG_UP" };
export type Of<T extends Event["type"]> = Extract<Event, { type: T }>;

export type Effect =
  | { do: "call"; reason: Reason; mode: Mode }
  | { do: "hang_up" }
  | { do: "let_go_of_speaker" }
  | { do: "use_call"; reason: Reason }
  | { do: "mourn_call"; failed: boolean }
  | { do: "start_timer" | "stop_timer"; timer: Timer; nth?: number }
  | { do: "stop_following" }
  // Leaves all that belonged to the chat before.
  | { do: "turn_to"; chat?: string }
  | { do: "open_chat"; chat: string; attempt: number }
  | { do: "show_chat"; opened: Opened }
  // Nobody is there to talk to.
  | { do: "stop_listening" }
  // Has the page look at what is asked now, and has ASKING happen.
  | { do: "look" }
  | { do: "seek"; job: number; work: Work }
  | { do: "go"; chat: string; made: boolean }
  | { do: "stopped_choosing" }
  // A question had its answer by voice.
  | { do: "answered" }
  // Sends a command's own words to the agent.
  | { do: "send_words"; said: Utterance }
  | { do: "send_held"; key: number }
  | { do: "dismiss_held"; key: number; all: boolean }
  | { do: "tell"; text: string }
  // Without a text, there is none any more.
  | { do: "notice"; text?: string }
  | { do: "cancel_turn"; turn: Turn; waiting: number }
  // Finds the words for a question.
  | { do: "put_question"; id: string; open: Open }
  | { do: "read_again"; id: string; words: Words }
  | { do: "read_question"; id: string; words: Words; parts: string[] }
  | { do: "stop_speaking" }
  | { do: "say"; key: number; words: Words; noMilestone: boolean }
  | { do: "stop"; key: number }
  // Has the user hear that what they said was sent.
  | { do: "tone" }
  // Says something once more, by all that decides whether it is said.
  | { do: "say_anew"; words: Words }
  // Has the request that it answers keep it.
  | { do: "hold_back"; words: Words }
  | { do: "drop_held_back" }
  // Nobody hears any more of what that turn said.
  | { do: "turn_silent"; turn: string }
  | { do: "answered_aloud"; words: Words }
  | { do: "heard_out"; id: string }
  // Looks which services there are.
  | { do: "look_again" }
  // Has the microphone open only while what it hears is wanted.
  | { do: "tune" }
  | { do: "discard_words"; key: number }
  | { do: "answer_words"; key: number; text: string }
  | { do: "correct_words"; key: number; id: string };

export type DeskRegion<S extends string, K extends Event["type"]> = Region<S, K, Context, Event, Effect>;

const regions = { link, chat, command, question, turn, speech, waiting };

export const deskChart = new Statechart<typeof regions, Context, Event, Effect>({
  regions, context: { attempt: 0, following: "connecting", recovered: false, keys: 0, job: 0, ...nothingSaid, ...nothingSent },
});

export type DeskSnapshot = Snapshot<typeof regions, Context>;

const voices = { closed: "closed", dialling: "opening", connected: "open", lost: "lost" } as const;

export type Shown = Pick<DeskState, "voice" | "recovered" | "problem" | "following" | "cutOff" | "command" | "question" | "seeking" | "doubtfulCancel" | "cancelling" | "speaking" | "reading" | "told" | "unspoken">;

// shownOf is what the page is told of it.
export function shownOf({ at, context }: DeskSnapshot): Shown {
  const heard = sourcesOf(context.playing);
  return {
    voice: voices[at.link],
    recovered: context.recovered,
    problem: at.chat === "missing" || at.chat === "unreachable" ? at.chat : undefined,
    following: context.following,
    cutOff: at.chat === "cut_off",
    command: context.command,
    question: context.question,
    seeking: at.command === "seeking",
    doubtfulCancel: context.doubtfulCancel,
    cancelling: at.turn === "cancelling" || at.turn === "doubtful_meanwhile",
    speaking: heard.length > 0,
    reading: heard.includes("reply"),
    told: context.told,
    unspoken: context.unspoken,
  };
}
