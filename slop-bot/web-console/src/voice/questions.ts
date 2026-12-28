import type { Doubt } from "@slop-factory/voice";
import { buttonsOfCancelling, buttonsOfCommand, buttonsOfWords, pressed, spoken, written, type Buttons } from "./buttons";
import { answerToCommand, isOfList, type Ask, type CommandQuestion } from "./command_question";
import type { CancelDoubt, CancelQuestion } from "./desk";
import { heldOrder } from "./held_orders";
import { asksForHelp } from "./help";
import { corrected, type Question } from "./outbox";
import { isNumber, parseAnswer } from "./phrases";
import { agreesToCancel, mayCancel, refusesToCancel } from "./spoken_order";
import type { Words } from "./spoken_request";
import { ticketReferences } from "./ticket_references";
import type { ChatState } from "./voice_chat";
import { clip, describe, targetName, ticketLine, type TicketTitle } from "./wording";

// How questions sound. None says "yes" or "no", in case the microphone picks
// one up. What there is to answer is on screen, and said to whoever asks for help or
// isn't understood. That has the answers in it, so it ends with words that are none:
// they are all that the microphone can still hear of it once it listens again.

type Lookup = (ticket: string) => Promise<TicketTitle>;
export type Open = Question | CommandQuestion | CancelQuestion;

const isCommand = (open: Open): open is CommandQuestion => "ask" in open;
export const isCancel = (open: Open): open is CancelQuestion => "turn" in open;
export const isSending = (open: Open): open is Question => !isCommand(open) && !isCancel(open);

// The whole of what would be sent is read out, however long, as a "yes" sends
// it: the user has to know what they agree to.
async function aboutSending({ why, text, chat }: Question, lookup: Lookup) {
  const quoted = `You said: ${text.trim().replace(/[.!?]+$/, "")}.`;
  if (why === "moved") return `${quoted} That was to ${clip(chat.title)}. Send it there?`;
  // One title at most. The screen has them all.
  const [reference] = ticketReferences(text);
  const line = reference ? ticketLine(reference.id, await lookup(reference.id)) : "";
  return [quoted, reference?.named ? line : "", "Is that right?"].filter(Boolean).join(" ");
}

// A question with such words in it could be taken for an order to drop it, by
// its own echo. "Start" and the like are what "stop" is heard as.
export const isLikeAnOrder = (text: string) => /stop|cancel|quiet|silence|shush|\b(?:start|step|top)/i.test(text);

// Three names have to fit.
const longestName = 45;

// isSayable reports whether a chat's name is one to read out: not too long, nor the
// time it was made, nor code, nor one that would keep "cancel" from being heard.
export const isSayable = ({ title }: Pick<ChatState, "title">) =>
  /\p{L}/u.test(title) && title.trim().length <= longestName && !/\d:\d\d|[_/\\{}<>[\]=|~^*@]/.test(title) && !isLikeAnOrder(title);

const numbers = ["First", "Second", "Third"];
const namesOf = (choices: Pick<ChatState, "title">[]) => choices.map(({ title }, i) => `${numbers[i]}, ${clip(title, longestName)}.`).join(" ");

// Any chat may be among those of the list, and some names are no words.
const isReadable = ({ name, choices, within }: Pick<Extract<Ask, { kind: "which" }>, "name" | "choices" | "within">) => !within || !!name || choices.every(isSayable);

function aboutChoice({ name, choices, within }: Extract<Ask, { kind: "which" }>) {
  const [only, ...others] = choices;
  if (!isReadable({ choices, within, name })) return others.length ? "Which chat?" : "Switch to the only other chat?";
  if (!others.length) return `Switch to ${clip(only.title)}?`;
  return `Which ${within && !name ? "chat" : "one"}? ${namesOf(choices)}`;
}

async function aboutCommand({ ask, text }: CommandQuestion, lookup: Lookup) {
  switch (ask.kind) {
    case "confirm": {
      const { command } = ask;
      const target = command.do === "switch" ? command.to : command.do === "create" ? command.for : undefined;
      const line = target?.kind === "ticket" ? ticketLine(target.id, await lookup(target.id)) : "";
      return [describe(command) + "?", line].filter(Boolean).join(" ");
    }
    case "which": return aboutChoice(ask);
    case "near": {
      const none = `No conversation is called ${clip(ask.name, 40)}.`;
      if (!ask.choices.length) return none;
      return ask.choices.length === 1 ? `${none} Did you mean ${clip(ask.choices[0].title)}?` : `${none} The closest are on screen.`;
    }
    case "held": return `You said: ${text.trim().replace(/[.!?]+$/, "")}. Send it?`;
    case "clear": return ask.count > 1 ? `Clear all ${ask.count}?` : `You said: ${text.trim().replace(/[.!?]+$/, "")}. Clear it?`;
    case "none": return `There is no conversation for ${targetName(ask.target)} yet. Start one?`;
    default: return "";
  }
}

const aboutCancelling = ({ chat, elsewhere }: CancelQuestion) => (elsewhere ? `In ${clip(chat.title)}. ` : "") + "Cancel the turn?";

export async function askAloud(open: Open, lookup: Lookup): Promise<string> {
  if (isCancel(open)) return aboutCancelling(open);
  return isCommand(open) ? aboutCommand(open, lookup) : aboutSending(open, lookup);
}

// isChoosing reports whether it asks which chat is meant.
export function isChoosing(open: Open) {
  return isCommand(open) && (open.ask.kind === "which" || open.ask.kind === "near");
}

export const buttonsOf = (open: Open): Buttons => isCancel(open) ? buttonsOfCancelling : isCommand(open) ? buttonsOfCommand(open) : buttonsOfWords(open);

const oneOf = (all: string[]) => all.length > 1 ? `${all.slice(0, -1).join(", ")} or ${all.at(-1)}` : all[0];

// options are what can be said in answer, by the buttons. as: how one is put.
function options(open: Open, as: (label: string) => string): string {
  const { yes, no, message } = buttonsOf(open);
  return oneOf([...isCommand(open) ? places(open.ask) : [], ...[yes, no, message].flatMap(label => label ? [as(label)] : []), ...besides(open)]);
}

// What picks one of several chats.
function places(ask: Ask) {
  if (ask.kind !== "which" && ask.kind !== "near") return [];
  if (ask.kind === "which" && ask.choices.length === 1) return ["“yes”"];
  return ask.choices.length ? ["its name", "“the first one”"] : [];
}

// What is on no button.
function besides(open: Open) {
  if (isSending(open)) return hasNumber(open) ? ["the right number"] : [];
  return isCommand(open) && open.ask.kind === "clear" && open.ask.count > 1 ? ["“the last one”"] : [];
}

const hasNumber = ({ why, doubts }: Question) => why === "doubts" && doubts.some(({ words }) => isNumber(words));

const closing = "What would you like to do?";
const bare = (text: string) => text.trim().replace(/[.!?]+$/, "");

// The page's words that tell the user what they can say.
function telling(before: string[], open: Open, after = [closing]): Words {
  return { text: [...before, `Say ${options(open, spoken)}.`, ...after].filter(Boolean).join(" "), source: "announcement", last: after.at(-1) };
}

// What it is about, in a few words.
function aboutShortly(open: Open) {
  if (isCancel(open)) return "End the agent’s turn?";
  if (isSending(open)) return `You said: ${clip(bare(open.text))}.`;
  const { ask, text } = open;
  switch (ask.kind) {
    case "confirm": return `${describe(ask.command)}?`;
    case "none": return `There is no conversation for ${targetName(ask.target)} yet. Make one?`;
    case "held": return `You said: ${clip(bare(text))}.`;
    case "clear": return ask.count > 1 ? `Clear all ${ask.count}?` : "Clear it?";
    default: return ask.kind !== "unconfirmed" && ask.within ? "Which chat?" : "Which conversation?";
  }
}

const notCaught = "I didn’t catch that.";

// askAgain is for an answer that came to nothing. why: what was wrong with it, if that
// isn't its words. said: what was heard. Over the list it is said back, as any chat
// there could have been meant. waits: after this the page only listens.
export function askAgain(open: Open, { said, why, waits }: { said: string; why?: string; waits?: boolean }): Words {
  const heard = isCommand(open) && isOfList(open) ? clip(bare(said)) : "";
  const first = why ?? (heard && !isLikeAnOrder(heard) ? `I heard “${heard}”.` : notCaught);
  return telling([first, aboutShortly(open)], open, waits ? ["Say “help” to hear what I asked.", "I’ll wait until you are ready."] : [closing]);
}

const doubted: Record<Doubt["reason"], (words: string) => string> = {
  unclear: words => `I’m not sure that I heard “${words}” right.`,
  corrected: words => `You gave more than one number, and I took ${words}.`,
  critical: words => `That can be hard to undo, so I check that ${words} is right.`,
  brief: () => "There was hardly any speech, so I may have misheard.",
  made_up: words => `“${words}” is sometimes heard when nobody said it.`,
};
const whyDoubted = (doubts: Doubt[]) => [...new Set(doubts.map(({ words, reason }) => doubted[reason](bare(words))))].join(" ");

const whyCancelling: Record<CancelDoubt, string> = {
  misheard: "I may have misheard you.",
  just_began: "It had only just begun as you spoke, so you may have meant the one before.",
  echo: "I was saying that myself, so it may not have been you.",
  other: "You may have meant something else that I was busy with.",
};

// waitsFor is what the page waits to hear, the words it is about and why it asks.
function waitsFor(open: Open): string[] {
  if (isCancel(open)) return [`I’m waiting to hear whether to end the agent’s turn${open.elsewhere ? ` in ${clip(open.chat.title)}` : ""}.`, whyCancelling[open.why]];
  if (isSending(open)) {
    const { why, text, chat, doubts } = open;
    const reason = why === "moved" ? `That was to ${clip(chat.title)}, and you have opened another conversation since.` : whyDoubted(doubts);
    return ["I’m waiting to hear whether to send a message.", `You said: ${bare(text)}.`, reason];
  }
  return waitsForCommand(open);
}

function waitsForCommand({ ask, text }: CommandQuestion): string[] {
  const said = text ? `You said: ${bare(text)}.` : "";
  switch (ask.kind) {
    case "confirm": return ["I’m waiting to hear whether I understood you.", said, `I take that as: ${describe(ask.command)}.`, whyDoubted(ask.doubts)];
    case "which": return ["I’m waiting to hear which conversation to go to.", said, ask.name ? "More than one may be meant." : "", isReadable(ask) ? namesOf(ask.choices) : "Their names are hard to read out."];
    case "near": return ["I’m waiting to hear which conversation to go to.", said, `None is called ${clip(ask.name, 40)}.`, ask.choices.length ? `The closest: ${namesOf(ask.choices)}` : ""];
    case "none": return ["I’m waiting to hear whether to make a new conversation.", said, `There is none for ${targetName(ask.target)} yet.`];
    case "held": return ["I’m waiting to hear whether to send something that I held back.", said, "I wasn’t sure that you meant it for the agent."];
    case "clear":
      if (ask.count === 1) return ["I’m waiting to hear whether to clear a message that wasn’t sent.", said, "You may have meant something else."];
      return [`I’m waiting to hear whether to clear ${ask.count} messages that weren’t sent. The last is: ${bare(text)}.`, "You may have meant only one of them."];
    default: return [];
  }
}

// helpWith is for whoever lost track of a question, or can't see it. They asked for it,
// so they hear it in quiet hours too.
export const helpWith = (open: Open): Words => ({ ...telling(waitsFor(open), open), wanted: true });

// How to answer by voice. Hands-free, the microphone listens for it once the
// question has been read.
export function howToAnswer(open: Open, handsFree: boolean): string {
  return (handsFree ? "Or answer aloud. " : "Or hold the button. ") + hint(open);
}

// What can be said in answer.
export const hint = (open: Open) => `Say ${options(open, written)}.`;

// identityOf is the same until something else is asked, whatever is typed meanwhile.
export function identityOf(open: Open | undefined) {
  if (!open) return undefined;
  if (isCancel(open)) return JSON.stringify(["cancel", open.chat.id, open.turn]);
  return isCommand(open) ? "command " + open.key : JSON.stringify([open.key, open.why, open.doubts]);
}

// answerToWords is what an answer given by voice says of something to send, if
// it is one.
export function answerToWords(question: Question, said: string, unclear: boolean): { is: "yes" | "no" } | { is: "number"; id: string } | undefined {
  if (asksForHelp(said)) return undefined;
  const button = pressed(buttonsOfWords(question), said);
  const answer = button ? { is: button } : parseAnswer(said);
  if (answer?.is === "no") return { is: "no" };
  if (answer?.is === "number") return corrected(question, answer.id) && { is: "number", id: answer.id };
  return answer?.is === "yes" && !unclear && question.text.trim() ? { is: "yes" } : undefined;
}

// answerToCancel is what an answer to "Cancel the turn?" says. "Cancel" alone is a
// "no" to any other question, and may well be a yes to this one. As what a yes does
// can't be taken back, it is neither, and is asked again. "Send it" agrees to nothing here.
export function answerToCancel(said: string, unclear: boolean): "yes" | "no" | undefined {
  if (asksForHelp(said)) return undefined;
  const button = pressed(buttonsOfCancelling, said);
  if (refusesToCancel(said) || button === "no") return "no";
  if (button === "yes") return unclear ? undefined : "yes";
  const answer = parseAnswer(said)?.is;
  if ((answer === "yes" && !/\bsend\b/i.test(said)) || agreesToCancel(said)) return unclear ? undefined : "yes";
  return answer === "no" && !mayCancel(said) && !/^\W*cancel it\b/i.test(said) ? "no" : undefined;
}

// mayAnswer reports whether words would answer a question if they were in no doubt, or
// are what people say to one.
export function mayAnswer(open: Open, said: string) {
  if (asksForHelp(said) || parseAnswer(said)) return true;
  if (isCancel(open)) return !!answerToCancel(said, false) || mayCancel(said);
  return !!(isCommand(open) ? answerToCommand(open, said, false) : answerToWords(open, said, false));
}

// mayAct reports whether an answer does what the end of a question may have said, as in
// "Send it?", "Clear it?" and "Cancel the turn?".
export function mayAct(open: Open | undefined, said: string) {
  const order = heldOrder(said);
  const button = open && pressed(buttonsOf(open), said);
  return button === "yes" || button === "message" || parseAnswer(said)?.is === "yes" || agreesToCancel(said) || (!!order && !order.ends);
}
