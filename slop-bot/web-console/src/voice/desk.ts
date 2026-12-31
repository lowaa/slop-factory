import type { KeyValueStore } from "@slop-factory/storage";
import type { MicrophoneOptions, MicrophoneProblem, OpenMicrophone, Player, Readiness, ReadinessWatch, TalkState, VoiceTransport } from "@slop-factory/voice";
import type { CommandQuestion } from "./command_question";
import type { HeldWords } from "./held";
import type { ChatName, Question } from "./outbox";
import type { PersonalState } from "./personal";
import { deaf } from "./services";
import type { Overrides } from "./settings";
import type { SettingsStore } from "./settings_store";
import type { Readable } from "./store";
import type { Renamed } from "./switchboard";
import type { ChatState, FollowEvent, VoiceChat, VoiceMessage } from "./voice_chat";
import type { TicketTitle } from "./wording";

export type Speaker = Player & { unlock(): Promise<void>; close(): Promise<void> };

export interface DeskParts {
  chat: VoiceChat;
  readiness: ReadinessWatch;
  transport: VoiceTransport;
  speaker: () => Speaker;
  // What Console knows, for finding and naming chats.
  ticket: (id: string) => Promise<TicketTitle>;
  repositories: () => Promise<string[]>;
  settings: SettingsStore;
  // Lasts as long as the browser's tab.
  storage: KeyValueStore;
  // A test's own.
  now?: () => Date;
  openMicrophone?: (options: MicrophoneOptions) => Promise<OpenMicrophone>;
}

// A turn, by the chat it is in.
export interface Turn {
  chat: ChatName;
  turn: string;
}

// Why it isn't clear that a turn is to be cancelled. misheard: the words are
// in doubt. just_began: another may have been running as the user spoke. echo: the
// page was saying that itself. other: the page had something of its own under way,
// which "cancel" may have been for.
export type CancelDoubt = "misheard" | "just_began" | "echo" | "other";

// Whether to cancel a turn, as it is asked. elsewhere: it is in another chat than the
// open one.
export interface CancelQuestion extends Turn {
  why: CancelDoubt;
  aloud: boolean;
  elsewhere: boolean;
}

export interface DeskState {
  chat?: ChatState;
  // Why there is no chat.
  problem?: "missing" | "unreachable";
  messages: VoiceMessage[];
  // Whether the chat is being followed, and so whether replies arrive.
  following: Extract<FollowEvent, { kind: "status" }>["status"];
  // The chat has been out of reach for too long to go on talking to it.
  cutOff: boolean;
  // Whether this conversation can use voice, once that is known.
  readiness?: Readiness;
  // Why this browser can't use a microphone here at all.
  microphone?: MicrophoneProblem;
  // The connection to Slop Voice. It comes back by itself after a loss.
  voice: "closed" | "opening" | "open" | "lost";
  // What had gone is back, but for the microphone, until the next press.
  recovered: boolean;
  // What is typed in place of talking. Offered once voice couldn't be used.
  draft?: string;
  // The replies that should have been read aloud and weren't, by message.
  unspoken: readonly string[];
  // Something sent before the page was reloaded may not have arrived.
  unsure: boolean;
  talk: TalkState;
  // Set for as long as a hands-free conversation goes on. hearing: the user
  // is talking.
  hands?: { muted: boolean; hearing: boolean };
  // How this conversation is heard and spoken.
  personal: PersonalState;
  // The messages read aloud, by ID, the latest last.
  told: readonly string[];
  // What was said is being written down.
  transcribing: boolean;
  sending: boolean;
  question?: Question;
  // What was heard hands-free and not sent, as nobody may have meant it.
  held: readonly HeldWords[];
  // What was, and was dismissed or left there. It isn't only this chat's.
  unsent: readonly HeldWords[];
  // A spoken cancellation to ask about first.
  doubtfulCancel?: CancelQuestion;
  cancelling: boolean;
  // About a command to the page. It comes before the other.
  command?: CommandQuestion;
  // A chat is being looked for or made.
  seeking: boolean;
  // Something is being read aloud. reading: it is a reply.
  speaking: boolean;
  reading: boolean;
  // What the page last said of itself, until the next press.
  announcement?: string;
  // How many chats the page has named by itself, for a list to know of it.
  named: number;
  // The chat that was renamed last, if that can be undone.
  renamed?: Renamed;
  // The last thing that went wrong, until the next press.
  notice?: string;
}

// What the desk needs of the page that shows it.
export interface DeskPage {
  // Shows a chat, as if the user had chosen it.
  go: (chat: string) => void;
  showList: (chat: string) => void;
  // Shows the chat again, in place of the list.
  hideList: (chat: string) => void;
}

// Desk is all that the page and the tests may use of the conversation: what
// happens goes in by these methods and by the desk's parts, and what comes of it
// goes out by the state and the parts. How long turns took is also told to the
// window, for its own measurements (TURN_EVENT).
export interface Desk {
  readonly state: Readable<DeskState>;
  // How loud the microphone is, which changes too often to be in the state.
  readonly level: Readable<number>;
  readonly readiness: ReadinessWatch;
  readonly chats: Pick<VoiceChat, "list">;

  // enter is for as long as the page is shown.
  enter(page: DeskPage): void;
  leave(): void;
  // setAway is for as long as the page shows something else than the chat, and no
  // sign of the microphone but for a question over the list. list: it is the list of
  // chats.
  setAway(away: boolean, list?: boolean): void;
  // unlock lets the page speak: a browser allows it only from a tap's handler,
  // so nothing may be awaited before it. It is for a tap that the desk isn't told
  // of, such as a link to a chat, and for typing. The others do it themselves.
  unlock(): void;

  select(chat: string | undefined): void;
  // retry opens a chat that couldn't be.
  retry(): void;
  // news is what is worth knowing of a chat before going back to it.
  news(chat: ChatState): "waiting" | "working" | "new" | undefined;
  createChat(): void;
  // rename returns what went wrong, if anything did.
  rename(chat: ChatName, title: string): Promise<string | undefined>;
  // unname gives the chat that was renamed last its old name again.
  unname(): Promise<void>;

  // press starts taking down what is said, until release or discard. It also
  // silences a reply, but never stops the agent's work.
  press(): void;
  release(): void;
  discard(): void;
  // startHandsFree keeps the microphone open until it is muted or ended, so
  // call it from the handler of a press.
  startHandsFree(): void;
  endHandsFree(): void;
  mute(muted: boolean): void;

  stopSpeaking(): void;
  // readAloud says a message that is on screen, or more of it.
  readAloud(message: string, how?: { moreDetail?: boolean }): void;

  // type keeps what is typed in place of talking, for the open chat.
  type(draft: string): void;
  sendTyped(): void;
  // settleUnsure is the user's word that they have looked.
  settleUnsure(): void;

  // The question about something to send, by its key.
  answer(question: number, text: string): void;
  revise(question: number, text: string): void;
  forget(question: number): void;

  // The question about a command to the page, by its key.
  acceptCommand(command: number): void;
  pickChat(command: number, chat: string): void;
  dropCommand(command: number): void;
  sendCommandAsMessage(command: number): void;

  // What was held back, by its key.
  sendHeld(held: number): void;
  // all: with those from before it too.
  dropHeldWords(held: number, all?: boolean): void;
  // showHeld is for as long as the page shows all that is held.
  showHeld(listing: boolean): void;

  // cancelTurn stops the agent's work on one turn, and is the only thing that
  // does. It is for a turn the user has seen running, so that one which began
  // as they reached for the button is left alone.
  cancelTurn(turn: Turn): Promise<void>;
  keepTurn(): void;

  // personalise changes this conversation alone.
  personalise(change: Overrides): void;
  resetPersonal(): void;
  // allow lets this conversation's words go to the services it uses, and
  // disallow holds for every conversation too.
  allow(): void;
  disallow(consent: string): void;
  goWithout(): void;
  speakAnyway(): void;
  // lookAgain asks Slop Voice what it offers now.
  lookAgain(): void;
  // sample says a sentence as this conversation is spoken.
  sample(): void;
}

// closed is what keeps even a working voice from a chat.
export function closed({ chat, following }: Pick<DeskState, "chat" | "following">) {
  if (chat?.archived) return "archived";
  if (chat?.workspaceUnavailable) return "read_only";
  return following === "unavailable" ? "gone" : undefined;
}

type Asking = Pick<DeskState, "command" | "question" | "doubtfulCancel" | "hands">;

// openQuestion is the one to answer now. Whether to cancel is asked before all of
// them, as the agent goes on meanwhile.
export function openQuestion({ command, question, doubtfulCancel }: Omit<Asking, "hands">) {
  return doubtfulCancel ?? command ?? question;
}

export const isAsking = (state: Omit<Asking, "hands">) => !!openQuestion(state);

// isForVoice reports whether the open question can be answered aloud now.
// Muted, it is for the screen alone.
export function isForVoice({ hands, ...asking }: Asking) {
  return !!openQuestion(asking)?.aloud && !hands?.muted;
}

export function canTalk(state: DeskState) {
  const { chat, cutOff, microphone, personal } = state;
  const open = openQuestion(state);
  return !!chat && !cutOff && !deaf(personal.services) && (!open || open.aloud) && !microphone;
}

export function canStartHandsFree(state: DeskState) {
  const { hands, talk, transcribing, readiness } = state;
  return !hands && !isAsking(state) && talk === "off" && !transcribing && canTalk(state) && readiness?.status === "ready" && readiness.handsFree;
}

// canUndoName reports whether the page's last words are about a new name.
export function canUndoName({ announcement, renamed }: Pick<DeskState, "announcement" | "renamed">) {
  return !!announcement && renamed?.told === announcement;
}
