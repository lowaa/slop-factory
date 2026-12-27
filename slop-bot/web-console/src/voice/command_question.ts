import type { Doubt } from "@slop-factory/voice";
import { heldOrder } from "./held_orders";
import type { Utterance } from "./outbox";
import { choiceAmong, find, parseAnswer, soundsCalled, type Answer, type Command, type Target } from "./phrases";
import type { ChatState, NewChat } from "./voice_chat";
import { scopeName } from "./wording";

// What the user is asked about a command. confirm: it may have been misheard.
// which: several chats go by that name, or, without a name, any but the open one
// was asked for. near: none goes by it, though these are close. none: there is no
// chat about that yet. unconfirmed: a new chat may or may not have been made. held:
// the user wants something sent that was held back, and has to hear what it is first.
export type Ask =
  | { kind: "confirm"; command: Command; doubts: Doubt[] }
  | { kind: "which"; name?: string; choices: ChatState[]; more: boolean }
  | { kind: "near"; name: string; choices: ChatState[]; more: boolean }
  | { kind: "none"; target: Subject }
  | { kind: "held"; held: number }
  | { kind: "unconfirmed"; wanted: NewChat };

export type Subject = Exclude<Target, { kind: "name" }>;

type Choosing = Extract<Ask, { kind: "which" | "near" }>;

export interface CommandQuestion extends Utterance {
  key: number;
  aloud: boolean;
  ask: Ask;
}

// What an answer given by voice says. all: dismiss all that is held. instead: ask
// that, as it is no more certain than the first.
export type CommandAnswer = { is: "yes" | "no" | "message" | "all" } | { is: "chat"; chat: string } | { is: "instead"; ask: Ask };

const isAmong = (ask: Ask): ask is Choosing => ask.kind === "which" || ask.kind === "near";

// answerToCommand is what an answer comes to, if it is one.
export function answerToCommand({ ask }: Pick<CommandQuestion, "ask">, text: string, unclear: boolean): CommandAnswer | undefined {
  const answer = parseAnswer(text);
  if (ask.kind === "held") return aboutHeld(text, unclear, answer);
  if (answer?.is === "no" || answer?.is === "message") return { is: answer.is };
  if (answer?.is === "number") return numbered(ask, answer.id);
  if (unclear) return undefined;
  if (isAmong(ask)) return chosen(choiceOf(ask, text, answer));
  return answer?.is === "yes" ? { is: "yes" } : undefined;
}

function aboutHeld(text: string, unclear: boolean, answer?: Answer): CommandAnswer | undefined {
  const order = heldOrder(text);
  if (order?.do === "dismiss" && order.all) return { is: "all" };
  if (answer?.is === "no" || order?.do === "dismiss") return { is: "no" };
  const agrees = answer?.is === "yes" || answer?.is === "message" || order?.do === "send";
  return agrees && !unclear ? { is: "yes" } : undefined;
}

const chosen = (chat: ChatState | undefined): CommandAnswer | undefined => chat && { is: "chat", chat: chat.id };

// A number is another ticket, which is asked about too: it is no more
// certain than the first. For chats to choose from it is a part of a name.
function numbered(ask: Ask, id: string): CommandAnswer | undefined {
  if (isAmong(ask)) return chosen(choiceOf(ask, id));
  const ticket: Subject = { kind: "ticket", id };
  const instead = (command: Command): CommandAnswer => ({ is: "instead", ask: { kind: "confirm", command, doubts: [{ words: id, reason: "corrected" }] } });
  if (ask.kind === "none" && ask.target.kind === "ticket") return instead({ do: "switch", to: ticket });
  if (ask.kind !== "confirm") return undefined;
  const { command } = ask;
  if (command.do === "switch" && command.to.kind === "ticket") return instead({ do: "switch", to: ticket });
  return command.do === "create" && command.for?.kind === "ticket" ? instead({ ...command, for: ticket }) : undefined;
}

// picks reports whether an answer is the name of just one of the chats that
// are asked about.
export function picks(question: CommandQuestion | undefined, text: string) {
  return !!question && isAmong(question.ask) && !!nameChosen(question.ask.choices, text);
}

// choiceOf is the chat that an answer chooses. Its name comes before a place,
// as "second" may be a part of it.
function choiceOf({ name, choices }: Choosing, text: string, answer?: Answer) {
  if (answer?.is === "choice") return choices.at(answer.at);
  if (answer?.is === "yes") return choices.length === 1 ? choices[0] : undefined;
  const one = nameChosen(choices, text);
  if (one) return one;
  const among = name ? choiceAmong(text, name) : undefined;
  return among?.is === "choice" ? choices.at(among.at) : undefined;
}

// nameChosen is the only one of the choices that goes by a name, or that sounds
// as if it did.
function nameChosen(choices: ChatState[], text: string) {
  const { clear, found, alike } = find(text, named(choices));
  const all = clear ? [...found, ...alike] : found.filter(one => soundsCalled(text, one));
  return all.length === 1 ? all[0].chat : undefined;
}

export const named = (chats: ChatState[]) => chats.map(chat => ({ chat, title: chat.title, also: scopeName(chat.scope) }));
