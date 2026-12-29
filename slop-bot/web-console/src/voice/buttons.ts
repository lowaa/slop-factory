import type { Ask, CommandQuestion } from "./command_question";
import type { Question } from "./outbox";

// What a question's buttons say, and so what can be said in their place: the cards,
// the hints and the answers all have it from here, so that a button can't have words
// that do nothing when they are said.

export interface Buttons {
  yes?: string;
  no: string;
  message?: string;
}

type Pressed = keyof Buttons;

const sending: Record<Question["why"], string> = {
  doubts: "Send", moved: "Send", continue: "Start and send", refused: "Try again", unknown: "Try again",
};

export const buttonsOfWords = ({ why }: Pick<Question, "why">): Buttons => ({ yes: sending[why], no: "Discard" });

// message: what was said may be sent to the agent instead, if there are any words.
const ofCommands: Record<Ask["kind"], Omit<Buttons, "message"> & { message?: true }> = {
  confirm: { yes: "Go ahead", no: "Cancel", message: true },
  which: { no: "Cancel", message: true },
  near: { no: "Cancel", message: true },
  none: { yes: "Start", no: "Cancel", message: true },
  held: { yes: "Send", no: "Don’t send" },
  clear: { yes: "Clear", no: "Keep" },
  unconfirmed: { yes: "Try again", no: "Leave it" },
};

const asMessage = "Send as a message";

export function buttonsOfCommand({ ask, text }: Pick<CommandQuestion, "ask" | "text">): Buttons {
  const { message, ...others } = ofCommands[ask.kind];
  const isOfList = (ask.kind === "which" || ask.kind === "near") && !!ask.within;
  return message && text && !isOfList ? { ...others, message: asMessage } : others;
}

export const buttonsOfCancelling: Buttons = { yes: "Yes, cancel it", no: "Keep it going" };

const all: Buttons[] = [...Object.keys(sending).map(why => buttonsOfWords({ why: why as Question["why"] })), ...Object.values(ofCommands).map(({ yes, no }) => ({ yes, no, message: asMessage })), buttonsOfCancelling]; // oxlint-disable-line typescript/no-unsafe-type-assertion -- its keys are nothing else

// Aloud the page calls these something else, that is heard as the same. While it says
// "cancel" or "start" itself, the user's "stop" could be its echo, and is ignored.
const saidAs: Record<string, string> = { Cancel: "leave it", Start: "go ahead", "Yes, cancel it": "yes" };

export const written = (label: string) => `“${label.charAt(0).toLowerCase()}${label.slice(1)}”`;
export const spoken = (label: string) => written(saidAs[label] ?? label);

const plain = (text: string) => text.toLowerCase().replace(/[’‘]/g, "'").replace(/[^\p{L}\p{N}' ]/gu, " ").replace(/\bdo not\b/g, "don't").trim().replace(/\s+/g, " ")
  .replace(/^(?:(?:ok|okay|please|just) )+/, "").replace(/(?: (?:please|now|then|thanks|thank you))+$/, "").replace(/\b(\S+)(?: \1)+(?= |$)/g, "$1");

const pronouns = new Set(["it", "that", "this"]);
const what = "(?: (?:it|that|this|them|that one|this one|the message))?";

// patternOf has a label with or without a word for what it is about: "Send" is "send
// it" too, and "Keep it going" is "keep going".
function patternOf(label: string) {
  const [first, ...others] = plain(label).split(" ");
  return new RegExp(`^${first}${others.map(word => pronouns.has(word) ? what : ` ${word}`).join("")}${what}$`);
}

// What people put before it, by which button it is.
const before: Record<Pressed, RegExp> = { yes: /^(?:(?:yes|yeah|yep|yup|sure) )+/, no: /^(?:(?:no|nope|nah) )+/, message: /^(?:no )+/ };

const patterns = new Map(all.flatMap(({ yes, no, message }) => [yes, no, message]).flatMap(label => label ? [[label, patternOf(label)] as const] : []));

// pressed is the button whose words those are.
export function pressed(buttons: Buttons, text: string): Pressed | undefined {
  const said = plain(text);
  return (["yes", "no", "message"] as const).find(which => {
    const label = buttons[which];
    const pattern = label && patterns.get(label);
    return !!pattern && (pattern.test(said) || pattern.test(said.replace(before[which], "")));
  });
}

// isLabel reports whether words are all that a button says, and nothing else.
export const isLabel = (label: string | undefined, text: string) => !!label && text.toLowerCase().replace(/[^\p{L}\p{N} ]/gu, "").trim() === label.toLowerCase();

// isButton reports whether words are any question's button.
export const isButton = (text: string) => all.some(buttons => !!pressed(buttons, text));
