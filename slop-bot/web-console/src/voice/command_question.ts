import type { Doubt } from "@slop-factory/voice";
import { buttonsOfCommand, pressed } from "./buttons";
import { heldOrder, type HeldOrder } from "./held_orders";
import { asksForHelp } from "./help";
import type { Utterance } from "./outbox";
import { choiceAmong, find, nameSaid, parseAnswer, placeIn, soundsCalled, type Answer, type Command, type Target } from "./phrases";
import type { ChatState, NewChat } from "./voice_chat";
import { scopeName } from "./wording";

// What the user is asked about a command. confirm: it may have been misheard.
// which: several chats go by that name, or, without a name, any but the open one
// was asked for. near: none goes by it, though these are close. none: there is no
// chat about that yet. unconfirmed: a new chat may or may not have been made. held:
// the user wants something sent that was held back, and has to hear what it is first.
// clear: they may want that one cleared, with those before it if count is more than one.
// within: the list of chats is open, and any of these can be named.
export type Ask =
  | { kind: "confirm"; command: Command; doubts: Doubt[] }
  | { kind: "which"; name?: string; choices: ChatState[]; more: boolean; within?: ChatState[] }
  | { kind: "near"; name: string; choices: ChatState[]; more: boolean; within?: ChatState[] }
  | { kind: "none"; target: Subject }
  | { kind: "held"; held: number }
  | { kind: "clear"; held: number; count: number }
  | { kind: "unconfirmed"; wanted: NewChat };

export type Subject = Exclude<Target, { kind: "name" }>;

type Choosing = Extract<Ask, { kind: "which" | "near" }>;

export interface CommandQuestion extends Utterance {
  key: number;
  aloud: boolean;
  ask: Ask;
}

// What an answer given by voice says. all: dismiss all that is held. newest: only the
// one that is asked about. instead: ask
// that, as it is no more certain than the first.
export type CommandAnswer = { is: "yes" | "no" | "message" | "all" | "newest" } | { is: "chat"; chat: string } | { is: "instead"; ask: Ask };

// How many chats are asked about at once, as they are read out.
const mostChoices = 3;

export const which = (name: string | undefined, chats: ChatState[], more = false): Extract<Ask, { kind: "which" }> =>
  ({ kind: "which", name, choices: chats.slice(0, mostChoices), more: more || chats.length > mostChoices });

export const near = (name: string, chats: ChatState[]): Extract<Ask, { kind: "near" }> =>
  ({ kind: "near", name, choices: chats.slice(0, mostChoices), more: false });

// isOfList reports whether a question is asked over the list of chats.
export const isOfList = (question: Pick<CommandQuestion, "ask"> | undefined) => !!question && isAmong(question.ask) && !!question.ask.within;

// isAboutHeld reports whether a question is about what is held.
export const isAboutHeld = (question: Pick<CommandQuestion, "ask"> | undefined) => question?.ask.kind === "held" || question?.ask.kind === "clear";

const isAmong = (ask: Ask): ask is Choosing => ask.kind === "which" || ask.kind === "near";

// answerToCommand is what an answer comes to, if it is one.
export function answerToCommand(question: Pick<CommandQuestion, "ask" | "text">, text: string, unclear: boolean): CommandAnswer | undefined {
  // Even if a chat is called that: it can still be chosen by its place.
  if (asksForHelp(text)) return undefined;
  const { ask } = question;
  const button = pressed(buttonsOfCommand(question), text);
  const answer: Answer | undefined = button ? { is: button } : parseAnswer(text);
  if (ask.kind === "held") return aboutHeld(text, unclear, answer);
  if (ask.kind === "clear") return aboutClearing(ask, text, answer);
  if (answer?.is === "no" || answer?.is === "message") return { is: answer.is };
  if (isAmong(ask)) return amongChats(ask, text, unclear, answer);
  if (answer?.is === "number") return numbered(ask, answer.id);
  if (unclear) return undefined;
  return answer?.is === "yes" ? { is: "yes" } : undefined;
}

// For chats to choose from, a number is a place or a part of a name.
function amongChats(ask: Choosing, text: string, unclear: boolean, answer?: Answer): CommandAnswer | undefined {
  return unclear && answer?.is !== "number" ? undefined : chosen(choiceOf(ask, text, answer)) ?? inList(ask, text);
}

function aboutHeld(text: string, unclear: boolean, answer?: Answer): CommandAnswer | undefined {
  const order = heldOrder(text);
  if (order?.do === "dismiss" && order.all === true) return { is: "all" };
  if (answer?.is === "no" || order?.do === "dismiss") return { is: "no" };
  const agrees = answer?.is === "yes" || answer?.is === "message" || order?.do === "send";
  return agrees && !unclear ? { is: "yes" } : undefined;
}

// Words that may mean either answer nothing where that differs.
const cleared = ({ all }: HeldOrder, count: number): CommandAnswer | undefined =>
  all === "perhaps" && count > 1 ? undefined : { is: all === true ? "all" : "newest" };

// What is cleared can still be sent, so it needn't be a clear yes.
function aboutClearing({ count }: Extract<Ask, { kind: "clear" }>, text: string, answer?: Answer): CommandAnswer | undefined {
  const order = heldOrder(text);
  if (order?.do === "dismiss" && !order.ends) return cleared(order, count);
  if (answer?.is === "no") return { is: "no" };
  if (answer?.is === "choice" && answer.at === -1) return { is: "newest" };
  return answer?.is === "yes" ? { is: count > 1 ? "all" : "newest" } : undefined;
}

const chosen = (chat: ChatState | undefined): CommandAnswer | undefined => chat && { is: "chat", chat: chat.id };

// A number is another ticket, which is asked about too: it is no more
// certain than the first.
function numbered(ask: Ask, id: string): CommandAnswer | undefined {
  const ticket: Subject = { kind: "ticket", id };
  const instead = (command: Command): CommandAnswer => ({ is: "instead", ask: { kind: "confirm", command, doubts: [{ words: id, reason: "corrected" }] } });
  if (ask.kind === "none" && ask.target.kind === "ticket") return instead({ do: "switch", to: ticket });
  if (ask.kind !== "confirm") return undefined;
  const { command } = ask;
  if (command.do === "switch" && command.to.kind === "ticket") return instead({ do: "switch", to: ticket });
  return command.do === "create" && command.for?.kind === "ticket" ? instead({ ...command, for: ticket }) : undefined;
}

// picks reports whether an answer is the name of a chat that is asked about, or a
// place among those. One that isn't on offer is an answer too, and asked about again.
export function picks(question: CommandQuestion | undefined, text: string) {
  return !!question && isAmong(question.ask) && (placeIn(text) !== undefined || !!(nameChosen(question.ask, text) ?? inList(question.ask, text)));
}

// comesFirst reports whether an answer that may be a place is a chat's name instead:
// all of it, as in "Second", or the number in it, as "2" is said for "Phase 2".
const comesFirst = ({ choices }: Choosing, chat: ChatState, said: string, answer?: Answer) =>
  soundsCalled(said, chat) || (answer?.is === "number" && choices.includes(chat));

// choiceOf is the chat that an answer chooses.
function choiceOf(ask: Choosing, text: string, answer?: Answer) {
  const { name, choices } = ask;
  if (answer?.is === "yes") return choices.length === 1 ? choices[0] : undefined;
  const said = answer?.is === "number" ? answer.id : text;
  const [one, at] = [nameChosen(ask, said), placeIn(text)];
  if (at !== undefined) return one && comesFirst(ask, one, said, answer) ? one : choices.at(at);
  if (one) return one;
  const among = name ? choiceAmong(text, name) : undefined;
  return among?.is === "choice" ? choices.at(among.at) : undefined;
}

// calledBy is the chats that go by a name, or that sound as if they did. sure:
// none of them only sounds like it.
function calledBy(chats: ChatState[], name: string) {
  const { clear, found, alike } = find(name, named(chats));
  const all = clear ? [...found, ...alike] : found.filter(one => soundsCalled(name, one));
  return { all: all.map(({ chat }) => chat), sure: clear && !alike.length };
}

// namesIn is what may be a name in an answer. All of it comes first, as "now" or
// "open" may be a part of one.
const namesIn = (text: string) => [text, nameSaid(text)];

// nameChosen is the only chat that goes by the name in an answer. Over the list it
// can be any there, but of several the only one that was offered is meant.
function nameChosen({ choices, within }: Choosing, text: string) {
  for (const name of namesIn(text)) {
    const { all, sure } = calledBy(within ?? choices, name);
    const offered = sure ? all.filter(chat => choices.includes(chat)) : [];
    if (all.length === 1) return all[0];
    if (offered.length === 1) return offered[0];
  }
  return undefined;
}

// inList asks about those in the list that go by a name, if there are several, or
// come close to it. What was asked already isn't asked anew.
function inList({ choices, within }: Choosing, text: string): CommandAnswer | undefined {
  if (!within) return undefined;
  const isAsked = (chats: ChatState[]) => chats.length >= choices.length && chats.every(chat => choices.includes(chat));
  const name = nameSaid(text);
  const { all } = calledBy(within, name);
  if (all.length) return isAsked(all) ? undefined : { is: "instead", ask: { ...which(name, all), within } };
  const close = find(name, named(within), true).found.map(({ chat }) => chat);
  return !close.length || isAsked(close) ? undefined : { is: "instead", ask: { ...near(name, close), within } };
}

export const named = (chats: ChatState[]) => chats.map(chat => ({ chat, title: chat.title, also: scopeName(chat.scope) }));
