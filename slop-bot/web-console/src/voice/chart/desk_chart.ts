import type { Doubt, Mode, OpenReason, ProgressFrequency, SpeechClass } from "@slop-factory/voice";
import type { CancelDoubt, CancelQuestion, DeskState, Turn } from "../desk";
import type { Ask } from "../command_question";
import type { Aloud } from "../echo";
import type { HeldFor, Stray } from "../held";
import type { ChatName, Question, Utterance } from "../outbox";
import type { Command } from "../phrases";
import type { Open } from "../questions";
import type { SpokenRequest, Words } from "../spoken_request";
import type { Work } from "../switchboard";
import type { FollowEvent, Snapshot as Opened } from "../voice_chat";
import { chat } from "./chat_region";
import { command, nothingCommanded, type Commands } from "./command_region";
import { held, nothingHeld, type Holding } from "./held_region";
import { link } from "./link_region";
import { isHandsFree } from "./listening";
import { microphone, type Facing, type HandsFreeEnd, type Said } from "./microphone_region";
import { question, type AnswerDoubt } from "./question_region";
import { nothingAsked, request, type Requests } from "./request_region";
import { nothingSaid, sourcesOf, speech, type Speech } from "./speech_region";
import { Statechart, type Condition, type Move, type Outcome, type Region, type Snapshot } from "./statechart";
import { turn } from "./turn_region";
import { nothingSent, waiting, type Standing, type Waiting } from "./waiting_region";

// What the Voice page is doing. voice_desk.ts tells it what happens, and carries out
// what it decides.

export type Following = Extract<FollowEvent, { kind: "status" }>["status"];
export type Reason = Exclude<OpenReason, "renewal">;
export type Timer = "cut_off" | "reopening" | "dying_away" | "words" | "news";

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

// Missed is of the question by that identity. at: when the last was, by the events' times.
interface Missed {
  id: string;
  count: number;
  at: number;
}

export interface Context extends Commands, Speech, Requests, Waiting, Holding {
  // What is being said now, by the button or hands-free. utterance: which one,
  // where Slop Voice says so.
  begun?: { said: Said; utterance?: number };
  // The question that was open as the button was last pressed.
  pressedOver?: string;
  // Hands-free, the user wants not to be heard.
  muted: boolean;
  // The page shows something else than the chat, such as the list of them.
  away: boolean;
  visit?: Visit;
  // Counts how often a chat was asked for. Only the last one's answer counts.
  attempt: number;
  // What the chat's connection last said of itself.
  following: Following;
  // What had gone is back, but for the microphone, until the next press.
  recovered: boolean;
  // What is asked about something to send, as the outbox has it.
  question?: Question;
  // By its identity, the one that was put to the user last.
  put?: string;
  // How often what was said to a question came to nothing, one time after another.
  missed?: Missed;
  // The last there was.
  reading?: Reading;
  // A spoken cancellation to ask about first. What else is asked waits for that.
  doubtfulCancel?: CancelQuestion;
}

export type Event =
  | { type: "PRESS"; facing: Facing }
  | { type: "RELEASE" }
  // opening: nothing was recorded yet.
  | { type: "SLIDE_OFF"; opening: boolean }
  // It is off, whoever saw to that.
  | { type: "MICROPHONE_OFF" }
  | { type: "HANDS_FREE_ON" }
  | { type: "END_HANDS_FREE"; why: HandsFreeEnd }
  | { type: "MUTE"; muted: boolean }
  // list: it is the list of chats that it shows.
  | { type: "AWAY"; away: boolean; list: boolean }
  // Hands-free, Slop Voice hears someone. request: what it is part of, unless it
  // is for a question. uninterrupted: as in Beside. owed: the agent has yet to get or
  // answer what the user said, or waits for them to answer it.
  | { type: "SPEECH_BEGAN"; utterance: number; facing: Facing; request: SpokenRequest; repeats: boolean; page: Aloud[]; uninterrupted: boolean; owed: boolean }
  | { type: "SPEECH_ENDED"; utterance: number }
  // The microphone was turned off, or failed, in the middle of it.
  | { type: "CUT_SHORT" }
  // The call for it is over. stays: the page is still shown.
  | { type: "HANDS_FREE_OFF"; stays: boolean }
  // A call is wanted, and it is time to make it.
  | { type: "REDIAL"; reason: Reason }
  | { type: "LINK_OPENED"; reason: Reason }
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
  // The user told the page to do something, or taps for a new chat. looking: what
  // was to be done before is only looked for so far, and comes to nothing now.
  | { type: "RUN"; command: Command; said: Utterance; looking: boolean }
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
  // Words that nobody may have meant for the agent are to be kept on screen.
  | { type: "HOLD"; words: Utterance; why: HeldFor; turn?: string; level?: number }
  // What the user says of what was held as they began to speak. unsure: they may have
  // meant something else.
  | { type: "ABOUT_HELD"; words: Utterance; unsure: boolean }
  | { type: "SEND_HELD"; key: number }
  // all: those before it, too. aloud: the user said so, and hears what came of it.
  | { type: "DISMISS_HELD"; key: number; all: boolean; aloud: boolean }
  // One of them was left for long enough.
  | { type: "CLEAR_DUE"; key: number }
  // listing: the page shows all of them, or no longer. hidden: it is out of sight.
  | { type: "SHOW_HELD"; listing: boolean; hidden: boolean }
  // Something changed that they may be kept for.
  | { type: "REST_HELD"; hidden: boolean }
  // The user has asked something of this chat, or of the page.
  | { type: "ASKED_ELSE" }
  // There is something held to tell of and nothing else goes on, or no longer.
  | { type: "CALM" }
  | { type: "STIR" }
  // It has been like that for a moment.
  | { type: "NEWS_DUE" }
  // Whoever comes back later may not know what was asked.
  | { type: "HUSH" }
  // All that belonged to the chat before is gone. looking: as in RUN.
  | { type: "TURNED"; looking: boolean }
  // Something may be asked now that wasn't. anew: the user has just come to
  // the chat, and hears it again.
  | { type: "ASKING"; question?: Question; anew: boolean }
  // How a question is to be read out, if it is. visit: the attempt at a chat that
  // it was put in. again: it was, but not to its end.
  | { type: "WORDED"; id: string; visit: number; words: Words; silent: boolean; again?: boolean }
  | { type: "NOT_SAID"; id: string }
  // One part of it was. sounds: the device isn't silent yet.
  | { type: "HEARD_OUT"; id: string; sounds: boolean }
  | { type: "FADED" }
  // What was said over a question came to nothing. reading: which one of it.
  | { type: "TALKED_OVER"; id: string; reading: number }
  // An answer by voice. held: by the button, so it was certainly for the page. echo: the
  // page was saying the same.
  | { type: "ANSWER"; id: string; text: string; unclear: boolean; held: boolean; echo: boolean; at: number }
  // What was said to a question may not have been the user's, or not that. noise: there
  // are no words to it.
  | { type: "ANSWER_DOUBTED"; id: string; text: string; why: AnswerDoubt; noise: boolean; held: boolean; at: number }
  // The user told the page to end the turn that ran as they spoke, if one did.
  // why: what speaks against it. waiting: how many prompts are behind it.
  | { type: "CANCEL_SAID"; turn?: Turn; why?: CancelDoubt; waiting: number }
  // aloud: the user said so, and hears what came of it.
  | { type: "CANCEL"; turn: Turn; waiting: number; aloud: boolean }
  | { type: "KEEP_TURN" }
  // over: it had ended by itself.
  | { type: "CANCEL_OVER"; chat: ChatName; outcome: "cancelled" | "over" | "unknown"; waiting: number; aloud: boolean }
  // An utterance has come to words. own: they are the page's own, heard through the
  // microphone. stray: why they may not be the user's to act on. level: how loud
  // they were. echo: the page was saying the same, though they may still be the user's.
  | { type: "WRITTEN"; said: Said; words: Utterance; own: boolean; stray?: Stray; echo?: boolean; level?: number }
  // The user goes on with a request, or begins one.
  | { type: "GOES_ON"; request: SpokenRequest }
  // What of a request could still be held back.
  | { type: "UNSENT"; request: SpokenRequest; words: Utterance[] }
  // An utterance is over. words: what it has for the request that it is part of.
  | { type: "WENT_ON"; said: Said; words?: Utterance }
  // All that belongs together of a request is to be dealt with. said: its last
  // utterance. last: nothing comes after it. asked: the agent waits for an answer.
  // choosing: the user may be choosing a chat still.
  | { type: "TAKEN_UP"; words: Utterance; said: Said; last: boolean; asked: boolean; choosing: boolean }
  // The user hasn't gone on.
  | { type: "NO_MORE"; request: SpokenRequest }
  // The user wants something sent that was held back, so it is in no doubt.
  | { type: "SENT_ANYWAY"; said: Pick<Said, "chat" | "turn">; words: Utterance }
  // A question about a request is about to be put to the user. quiet: as in SAY.
  | { type: "ASKED_ABOUT"; request: SpokenRequest; quiet: boolean }
  // The user hears that, or never will.
  | { type: "ALOUD"; words: Words }
  // Nothing of the chat before is said any more.
  | { type: "GONE_ELSEWHERE" }
  // Something is to be read aloud. quiet: only what is asked for is. unsent: some of
  // the request it answers is still to be sent. at: when this is, as in all that
  // follow.
  | { type: "SAY"; words: Words; quiet: boolean; unsent: boolean; progress: ProgressFrequency; at: number }
  // The user no longer holds the button, whatever ended that, or lost the call as they held it.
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
  // What a request held back may be said by now. unsent: as in SAY.
  | { type: "SAY_HELD"; unsent: boolean }
  // It had been answered before it was sent, so nothing of that is said.
  | { type: "ANSWERED_BEFORE"; request: SpokenRequest }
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
  // Lets the page speak, at a tap.
  | { do: "unlock" }
  | { do: "open_microphone" }
  // Drops what the microphone has heard, and lets go of it.
  | { do: "discard_audio" }
  // Hands-free lasts as long as the page is in sight, and the screen on.
  | { do: "begin_watch" | "end_watch" }
  // stays: the page is still shown.
  | { do: "leave_hands_free"; stays: boolean }
  // Takes away what the page said last.
  // unheard: speech began, and may be the page's own voice, so what is kept stays.
  | { do: "wipe"; unheard?: boolean }
  | { do: "rest_held" }
  // Has what the user said written down: by the button, or hands-free.
  | { do: "take_down"; said: Said }
  | { do: "write_down"; utterance: number; said: Said }
  // Nothing of it is sent.
  | { do: "drop_words"; said: Said }
  // Has a request go on, or begin.
  | { do: "go_on"; request: SpokenRequest }
  // Has the outbox give back what of a request isn't on its way.
  | { do: "take_back"; request: SpokenRequest }
  | { do: "went_on"; said: Said; words?: Utterance }
  | { do: "take_up"; words: Utterance; said: Said; last: boolean }
  // Has NO_MORE happen unless the user goes on within a moment.
  | { do: "wait_for_more" | "stop_waiting"; request: SpokenRequest }
  // Does what the page was told, and sends the agent everything else. read: the
  // user has seen the text and asked for it to be sent.
  | { do: "obey"; words: Utterance; read: boolean }
  // Has HOLD happen.
  | { do: "hold"; words: Utterance; why: HeldFor; turn?: string; level?: number }
  // The same, unless they are what a chat is called.
  | { do: "name_or_hold"; words: Utterance; turn?: string }
  | { do: "obey_about_held"; words: Utterance; unsure: boolean }
  | { do: "cancel_spoken"; said: Pick<Said, "chat" | "turn">; why?: CancelDoubt }
  // Says more of a reply.
  | { do: "read_more"; message: string }
  | { do: "give_answer"; id: string; text: string; doubts: Doubt[]; held: boolean; echo: boolean }
  // Has ANSWER_DOUBTED happen.
  | { do: "doubt_answer"; id: string; text: string; why: AnswerDoubt; noise: boolean; held: boolean }
  | { do: "talked_over"; over: NonNullable<Said["over"]> }
  // Has what a request held back said, if it may be.
  | { do: "say_held" }
  | { do: "release_speech" }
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
  // Shows the chat again, in place of the list.
  | { do: "hide_list" }
  | { do: "stopped_choosing" }
  // A question had its answer by voice.
  | { do: "answered" }
  // Sends a command's own words to the agent.
  | { do: "send_words"; said: Utterance }
  | { do: "send_held"; key: number }
  // As the user said.
  | { do: "dismiss_held"; key: number; all: boolean }
  // Has CLEAR_DUE happen for those words after a while.
  | { do: "start_clearing" | "stop_clearing"; key: number }
  | { do: "ask"; said: Utterance; ask: Ask }
  // Has SENT_ANYWAY happen.
  | { do: "send_anyway"; said: Pick<Said, "chat" | "turn">; words: Utterance }
  // The user is as quiet as that, too.
  | { do: "take_for_usual"; level: number }
  // aside: as in Words.
  | { do: "tell"; text: string; aside?: boolean }
  // Without a text, there is none any more (too: but those). too: it is kept beside the next ones, as
  // the only word on something the user said.
  | { do: "notice"; text?: string; too?: boolean }
  | { do: "cancel_turn"; turn: Turn; waiting: number; aloud: boolean }
  // The user said so, once asked.
  | { do: "agree_to_cancel"; turn: Turn }
  | { do: "keep_turn" }
  // Finds the words for a question.
  | { do: "put_question"; id: string; visit: number; open: Open }
  | { do: "read_again"; id: string; visit: number; words: Words }
  | { do: "read_question"; id: string; words: Words; parts: string[] }
  | { do: "stop_speaking" }
  | { do: "say"; key: number; words: Words; noMilestone: boolean }
  | { do: "stop"; key: number }
  // Has the user hear that what they said was sent.
  | { do: "tone" }
  // Says something once more, by all that decides whether it is said.
  | { do: "say_anew"; words: Words }
  // Nobody hears any more of what that turn said.
  | { do: "turn_silent"; turn: string }
  | { do: "answered_aloud"; words: Words }
  | { do: "heard_out"; id: string }
  // Looks which services there are.
  | { do: "look_again" }
  | { do: "discard_words"; key: number }
  | { do: "answer_words"; key: number; text: string }
  | { do: "correct_words"; key: number; id: string };

export type DeskMoves<S extends string, T extends Event["type"]> = Move<S, Context, Of<T>, Effect>[];
export type DeskCondition<T extends Event["type"]> = Condition<Context, Of<T>>;
export type Did = Outcome<Context, Effect>;
export type DeskRegion<S extends string, K extends Event["type"]> = Region<S, K, Context, Event, Effect>;

const regions = { link, chat, command, question, turn, speech, microphone, request, waiting, held };

export const deskChart = new Statechart<typeof regions, Context, Event, Effect>({
  regions, context: { attempt: 0, following: "connecting", recovered: false, muted: false, away: false, ...nothingCommanded, ...nothingSaid, ...nothingAsked, ...nothingSent, ...nothingHeld },
});

export type DeskSnapshot = Snapshot<typeof regions, Context>;

const voices = { closed: "closed", dialling: "opening", connected: "open", lost: "lost" } as const;

export type Shown = Pick<DeskState, "voice" | "recovered" | "problem" | "following" | "cutOff" | "command" | "question" | "seeking" | "doubtfulCancel" | "cancelling" | "speaking" | "reading" | "told" | "unspoken" | "hands" | "held" | "unsent">;

// shownOf is what the page is told of it.
export function shownOf({ at, context }: DeskSnapshot): Shown {
  const heard = sourcesOf(context.playing);
  return {
    voice: voices[at.link],
    recovered: context.recovered,
    problem: at.chat === "missing" || at.chat === "unreachable" ? at.chat : undefined,
    following: context.following,
    cutOff: at.chat === "cut_off",
    // One thing is asked at a time. What waits is shown after that.
    command: context.doubtfulCancel ? undefined : context.command,
    question: context.doubtfulCancel ? undefined : context.question,
    seeking: at.command === "seeking",
    doubtfulCancel: context.doubtfulCancel,
    cancelling: at.turn === "cancelling" || at.turn === "doubtful_meanwhile",
    speaking: heard.length > 0,
    reading: heard.includes("reply"),
    told: context.told,
    unspoken: context.unspoken,
    held: context.held,
    unsent: context.unsent,
    hands: isHandsFree(at) ? { muted: context.muted, hearing: at.microphone === "hearing" } : undefined,
  };
}
