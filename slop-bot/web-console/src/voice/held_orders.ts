import type { Utterance } from "./outbox";

// What the user says of the words that are held back. all: not the newest
// alone, or perhaps not. plain: it says outright that they are what it is about.
// loose: it may be an answer to the agent, or the last one to the page said again.
// asked: only if the agent has just asked something. ends: it is for whatever else there is
// to end, and about them only if there is nothing.
export interface HeldOrder {
  do: "dismiss" | "send";
  all?: boolean | "perhaps";
  plain?: boolean;
  loose?: boolean | "asked";
  ends?: boolean;
}

const one = "(?:that|this|it|that one|this one|the last one|(?:the|that|this) message)";
const every = "(?:all|everything|them|them all|all of (?:them|those)|(?:all )?(?:the |those )?messages)";
// With nothing held these are work for the agent.
const clear = "(?:clear|delete|get rid of)";
const anyOf = `(?:dismiss|discard|${clear})`;
const kept = "(?:held|unsent)";
// What "dismiss all" is heard as at times (slop-voice/accuracy/README.md).
const misheard = "dismiss?(?:all?| al| or| ola|able)|dismis all";
// And "discard".
const discard = "(?:discarde?|disguard)";
const everyAsHeard = `(?:${every}|all the)`;

const orders = ([
  [`dismiss(?: ${one})?`, { do: "dismiss" }],
  [`dismiss ${every}`, { do: "dismiss", all: true }],
  [misheard, { do: "dismiss", all: true }],
  ["this missile", { do: "dismiss", all: true, loose: true }],
  // It hears that for "dismiss" too.
  ["dismissed", { do: "dismiss", all: "perhaps", loose: true }],
  // As "dismiss", but people ask an agent to discard things, and it asks whether to.
  [`${discard}(?: ${one})?`, { do: "dismiss", loose: "asked" }],
  [`${discard} ${everyAsHeard}`, { do: "dismiss", all: true, loose: "asked" }],
  [`${clear} ${one}`, { do: "dismiss", loose: true }],
  [`${clear} ${every}`, { do: "dismiss", all: true, loose: true }],
  ["cancel(?: that| this| it)?|never ?mind|forget (?:it|that)", { do: "dismiss", ends: true }],
  [`${anyOf} (?:the |that |this )?${kept} message`, { do: "dismiss", plain: true }],
  [`${anyOf} (?:all )?(?:the |those )?${kept} messages`, { do: "dismiss", all: true, plain: true }],
  [`send(?: it)?|yes send ${one}`, { do: "send", loose: true }],
  [`send ${one}`, { do: "send" }],
  [`send (?:the |that |this )?${kept} message`, { do: "send", plain: true }],
] satisfies [string, HeldOrder][]).map(([words, order]): [RegExp, HeldOrder] => [new RegExp(`^(?:${words})$`), order]);

const plain = (text: string) => text.toLowerCase().replace(/\p{P}/gu, " ").trim().split(/\s+/).join(" ")
  .replace(/^(?:(?:ok|okay|please|now) )+/, "").replace(/(?: (?:please|now|thanks|thank you))+$/, "");

export function heldOrder(text: string): HeldOrder | undefined {
  const words = plain(text);
  return orders.find(([pattern]) => pattern.test(words))?.[1];
}

const dropping = new RegExp(`^(?:(?:dismiss|${discard})(?: ${one}| ${everyAsHeard})?|${misheard}|this missile|dismissed)$`);

// isDropping reports whether words are "discard" or "dismiss", which mean the same in
// answer to a question: no.
export const isDropping = (text: string) => dropping.test(plain(text).replace(/^(?:(?:no|nope) )+/, ""));

// orderIn is what an utterance says of what was held as it began. With nothing
// held, the words are for the agent.
export function orderIn({ text, held }: Pick<Utterance, "text" | "held">) {
  return held === undefined ? undefined : heldOrder(text);
}
