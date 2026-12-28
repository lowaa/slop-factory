import type { Doubt, SpeechSource } from "@slop-factory/voice";
import { orderIn } from "./held_orders";
import type { ChatName, Utterance } from "./outbox";
import { parseCommand } from "./phrases";

// Words are something to read aloud.
export interface Words {
  text: string;
  source: SpeechSource;
  // The message it is from.
  message?: string;
  // The turn it answers, if it is the first to say so.
  turn?: string;
  // What it was said in answer to, or asks about.
  request?: SpokenRequest;
  // The question it reads out, by its identity.
  question?: string;
  // It came while the user was talking.
  heldUp?: boolean;
  // The user asked for just this, so quiet hours don't keep it back.
  wanted?: boolean;
  moreDetail?: boolean;
  // Progress that the reply has overtaken: only what must be heard is said.
  late?: boolean;
  // The page's word on what it did with the user's words.
  aside?: boolean;
  // It tells of what is held, so whoever says "cancel" to it means that.
  news?: boolean;
  // It only fills the silence while the agent works, and gives way to anything.
  filler?: boolean;
  // As in Aloud.
  last?: string;
}

const isBrief = ({ reason }: Doubt) => reason === "brief";

// joined is one utterance made of several, said one after the other. A brief
// one is no longer in doubt as the end of something longer.
function joined(parts: readonly Utterance[]): Utterance {
  const last = parts.at(-1)!;
  const longer = parts.some(({ doubts }) => !doubts.some(isBrief));
  const doubts = parts.flatMap(part => part.doubts).filter(doubt => !longer || !isBrief(doubt));
  return { ...last, text: parts.map(({ text }) => text).join(" "), doubts, held: parts[0].held, scrap: parts.every(({ scrap }) => scrap), joined: parts.length > 1 || last.joined };
}

// inWholes gives what is to be done now, in order. A command to the page is one
// whether a pause cut it in two or it was said right after something else.
// One said without "chat" may be work, so it doesn't stand apart. Nor does an
// order about what is held that the user went on after: it may be the start of
// something else.
export function inWholes(parts: readonly Utterance[]): Utterance[] {
  if (!parts.length) return [];
  const all = joined(parts);
  if (parts.length < 2 || parseCommand(all.text) || orderIn(all)) return [all];
  const whole: Utterance[][] = [[]];
  for (const part of parts) {
    const command = parseCommand(part.text);
    const order = part === parts.at(-1) ? orderIn(part) : undefined;
    if ((command && !(command.do === "switch" && command.loose)) || (order && !order.loose && !order.ends)) whole.push([part], []);
    else whole.at(-1)!.push(part);
  }
  return whole.filter(some => some.length).map(joined);
}

// SpokenRequest is what the user asks hands-free, until they hear something
// back: which one it is, and what became of it in the chat. How far they have got
// with it is in the chart.
export class SpokenRequest {
  readonly chat: ChatName;
  // The prompts it was sent as so far, by message.
  readonly prompts: string[] = [];

  constructor(chat: ChatName) {
    this.chat = chat;
  }
}
