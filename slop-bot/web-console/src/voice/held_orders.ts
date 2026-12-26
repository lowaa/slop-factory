import type { Utterance } from "./outbox";

// What the user says of the words that are held back. all: not the newest
// alone. plain: it says outright that they are what it is about. loose: it may
// be an answer to the agent.
export interface HeldOrder {
  do: "dismiss" | "send";
  all?: boolean;
  plain?: boolean;
  loose?: boolean;
}

const one = "(?:that|this|it|that one|this one|the last one|(?:the|that|this) message)";
const every = "(?:all|everything|them|them all|all of (?:them|those)|(?:all )?(?:the |those )?messages)";

// Not "dismiss" alone, which the page's own "dismissed" could be heard as, nor
// "delete that", which is work for the agent.
const orders: [RegExp, HeldOrder][] = [
  [new RegExp(`^dismiss ${one}$`), { do: "dismiss" }],
  [new RegExp(`^dismiss ${every}$`), { do: "dismiss", all: true }],
  [/^dismiss (?:the |that |this )?(?:held|unsent) message$/, { do: "dismiss", plain: true }],
  [/^dismiss (?:all )?(?:the |those )?(?:held|unsent) messages$/, { do: "dismiss", all: true, plain: true }],
  [/^send it$/, { do: "send", loose: true }],
  [new RegExp(`^send ${one}$`), { do: "send" }],
  [/^send (?:the |that |this )?(?:held|unsent) message$/, { do: "send", plain: true }],
];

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
