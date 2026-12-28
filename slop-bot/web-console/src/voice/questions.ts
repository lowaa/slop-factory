import { isOfList, type Ask, type CommandQuestion } from "./command_question";
import type { CancelQuestion } from "./desk";
import { corrected, type Question } from "./outbox";
import { isNumber, parseAnswer } from "./phrases";
import { agreesToCancel, mayCancel, refusesToCancel } from "./spoken_order";
import { ticketReferences } from "./ticket_references";
import type { ChatState } from "./voice_chat";
import { clip, describe, targetName, ticketLine, type TicketTitle } from "./wording";

// How questions sound. None says "yes" or "no", in case the microphone picks
// one up. What there is to answer is on screen.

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

function aboutChoice({ name, choices, within }: Extract<Ask, { kind: "which" }>) {
  const [only, ...others] = choices;
  if (within && !name && !choices.every(isSayable)) return others.length ? "Which chat?" : "Switch to the only other chat?";
  if (!others.length) return `Switch to ${clip(only.title)}?`;
  return `Which ${within && !name ? "chat" : "one"}? ${choices.map(({ title }, i) => `${numbers[i]}, ${clip(title, longestName)}.`).join(" ")}`;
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

function howToChoose(open: Open) {
  const none = isCommand(open) && open.ask.kind === "near" && !open.ask.choices.length;
  return none ? "Say “cancel” to leave it." : "Which conversation? Say “the first one”, or its name.";
}

function againShortly(open: Open) {
  if (isCancel(open)) return aboutCancelling(open);
  if (!isCommand(open)) return "Is it right?";
  if (open.ask.kind === "clear") return open.ask.count > 1 ? `Clear all ${open.ask.count}?` : "Clear it?";
  return open.ask.kind === "held" ? "Send it?" : "Is it right?";
}

// said: what was heard. Over the list it is said back, as any chat there could
// have been meant.
export function askAgain(open: Open, said: string) {
  if (isCommand(open) && isOfList(open)) {
    const heard = clip(said.replace(/[.!?]+$/, ""));
    return `${heard && !isLikeAnOrder(heard) ? `I heard “${heard}”.` : "I didn’t catch that."} Which chat? Say its name, or “the first one”.`;
  }
  return "I didn’t catch that. " + (isChoosing(open) ? howToChoose(open) : againShortly(open));
}

// How to answer by voice. Hands-free, the microphone listens for it once the
// question has been read.
export function howToAnswer(open: Open, handsFree: boolean): string {
  return (handsFree ? "Or answer aloud. " : "Or hold the button. ") + hint(open);
}

// What can be said in answer.
export function hint(open: Open): string {
  if (isSending(open)) {
    const number = open.why === "doubts" && open.doubts.some(({ words }) => isNumber(words));
    return number ? "Say “yes”, “no” or the right number." : "Say “yes” or “no”.";
  }
  if (isCancel(open)) return "Say “yes” or “no”.";
  const { ask } = open;
  if (ask.kind === "which" && ask.choices.length > 1) return "Say its name, or “the first one”.";
  if (ask.kind === "near") return ask.choices.length ? "Say its name, “the first one” or “no”." : "Say “no” to leave it.";
  if (ask.kind === "clear" && ask.count > 1) return "Say “yes”, “no” or “the last one”.";
  return "Say “yes” or “no”.";
}

// identityOf is the same until something else is asked, whatever is typed meanwhile.
export function identityOf(open: Open | undefined) {
  if (!open) return undefined;
  if (isCancel(open)) return JSON.stringify(["cancel", open.chat.id, open.turn]);
  return isCommand(open) ? "command " + open.key : JSON.stringify([open.key, open.why, open.doubts]);
}

// answerToWords is what an answer given by voice says of something to send, if
// it is one.
export function answerToWords(question: Question, said: string, unclear: boolean): { is: "yes" | "no" } | { is: "number"; id: string } | undefined {
  const answer = parseAnswer(said);
  if (answer?.is === "no") return { is: "no" };
  if (answer?.is === "number") return corrected(question, answer.id) && { is: "number", id: answer.id };
  return answer?.is === "yes" && !unclear && question.text.trim() ? { is: "yes" } : undefined;
}

// answerToCancel is what an answer to "Cancel the turn?" says. "Cancel" alone is a
// "no" to any other question, and may well be a yes to this one. As what a yes does
// can't be taken back, it is neither, and is asked again. "Send it" agrees to nothing here.
export function answerToCancel(said: string, unclear: boolean): "yes" | "no" | undefined {
  if (refusesToCancel(said)) return "no";
  const answer = parseAnswer(said)?.is;
  if ((answer === "yes" && !/\bsend\b/i.test(said)) || agreesToCancel(said)) return unclear ? undefined : "yes";
  return answer === "no" && !mayCancel(said) && !/^\W*cancel it\b/i.test(said) ? "no" : undefined;
}
