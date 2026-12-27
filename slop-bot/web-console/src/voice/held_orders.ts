import type { Utterance } from "./outbox";

// What the user says of the words that are held back. all: not the newest
// alone, or perhaps not. plain: it says outright that they are what it is about.
// loose: it may be an answer to the agent. ends: it is for whatever else there is
// to end, and about them only if there is nothing.
export interface HeldOrder {
  do: "dismiss" | "send";
  all?: boolean | "perhaps";
  plain?: boolean;
  loose?: boolean;
  ends?: boolean;
}

const one = "(?:that|this|it|that one|this one|the last one|(?:the|that|this) message)";
const every = "(?:all|everything|them|them all|all of (?:them|those)|(?:all )?(?:the |those )?messages)";
// With nothing held these are work for the agent.
const clear = "(?:clear|delete|discard|get rid of)";
const kept = "(?:held|unsent)";
// What "dismiss all" is heard as at times (slop-voice/accuracy/README.md).
const misheard = "dismiss?(?:all?| al| or| ola|able)|dismis all";

const orders = ([
  [`dismiss(?: ${one})?`, { do: "dismiss" }],
  [`dismiss ${every}`, { do: "dismiss", all: true }],
  [misheard, { do: "dismiss", all: true }],
  ["this missile", { do: "dismiss", all: true, loose: true }],
  // It hears that for "dismiss" too.
  ["dismissed", { do: "dismiss", all: "perhaps", loose: true }],
  [`${clear} ${one}`, { do: "dismiss", loose: true }],
  [`${clear} ${every}`, { do: "dismiss", all: true, loose: true }],
  ["cancel(?: that| this| it)?|never ?mind|forget (?:it|that)", { do: "dismiss", ends: true }],
  [`(?:dismiss|${clear}) (?:the |that |this )?${kept} message`, { do: "dismiss", plain: true }],
  [`(?:dismiss|${clear}) (?:all )?(?:the |those )?${kept} messages`, { do: "dismiss", all: true, plain: true }],
  [`send(?: it)?|yes send ${one}`, { do: "send", loose: true }],
  [`send ${one}`, { do: "send" }],
  [`send (?:the |that |this )?${kept} message`, { do: "send", plain: true }],
] satisfies [string, HeldOrder][]).map(([words, order]): [RegExp, HeldOrder] => [new RegExp(`^(?:${words})$`), order]);

export function heldOrder(text: string): HeldOrder | undefined {
  const words = text.toLowerCase().replace(/\p{P}/gu, " ").trim().split(/\s+/).join(" ")
    .replace(/^(?:(?:ok|okay|please|now) )+/, "").replace(/(?: (?:please|now|thanks|thank you))+$/, "");
  return orders.find(([pattern]) => pattern.test(words))?.[1];
}

// orderIn is what an utterance says of what was held as it began. With nothing
// held, the words are for the agent.
export function orderIn({ text, held }: Pick<Utterance, "text" | "held">) {
  return held === undefined ? undefined : heldOrder(text);
}
