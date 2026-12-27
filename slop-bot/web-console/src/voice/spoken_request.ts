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
  // It only fills the silence while the agent works, and gives way to anything.
  filler?: boolean;
}

const isBrief = ({ reason }: Doubt) => reason === "brief";

// joined is one utterance made of several, said one after the other. A brief
// one is no longer in doubt as the end of something longer.
function joined(parts: Utterance[]): Utterance {
  const last = parts.at(-1)!;
  const longer = parts.some(({ doubts }) => !doubts.some(isBrief));
  const doubts = parts.flatMap(part => part.doubts).filter(doubt => !longer || !isBrief(doubt));
  return { ...last, text: parts.map(({ text }) => text).join(" "), doubts, held: parts[0].held, scrap: parts.every(({ scrap }) => scrap) };
}

// SpokenRequest is what the user asks hands-free, until they hear something
// back. A pause may have ended a turn in the middle of it, so what they say
// next is more of the same. It has all that is held back meanwhile: words that
// weren't sent yet, and replies to only a part.
export class SpokenRequest {
  readonly chat: ChatName;
  // The prompts it was sent as so far, by message.
  readonly prompts: string[] = [];
  // A question about it is on its way and hasn't been heard, so the user may
  // still go on.
  asking = false;
  // The utterances whose words aren't known yet.
  private readonly saying = new Set<object>();
  private parts: Utterance[] = [];
  private held: Words[] = [];
  // What may be only the start of a command, waiting a moment for the rest.
  private waiting?: Utterance;

  constructor(chat: ChatName) {
    this.chat = chat;
  }

  // The user goes on. unsent is what of it can still be held back, which was
  // said before anything that is still to be taken.
  goesOn(utterance: object, unsent: Utterance[]) {
    this.asking = false;
    this.saying.add(utterance);
    if (this.waiting) this.parts.unshift(this.waiting);
    this.waiting = undefined;
    this.parts.unshift(...unsent);
  }

  // wait keeps what may be the start of a command until the user goes on, or
  // until it is wanted all the same.
  wait(words: Utterance) {
    this.waiting = words;
  }

  // waited gives what was kept, if the user didn't go on.
  waited(words: Utterance): Utterance | undefined {
    if (this.waiting !== words) return undefined;
    this.waiting = undefined;
    return words;
  }

  // said is how an utterance came out, with no words if it was nothing.
  said(utterance: object, words?: Utterance) {
    this.saying.delete(utterance);
    if (words) this.parts.push(words);
  }

  // Whether the user is in the middle of it, as far as is known.
  get unfinished() {
    return this.saying.size > 0;
  }

  // take gives what is to be done now, in order. A command to the page is one
  // whether a pause cut it in two or it was said right after something else.
  // One said without "chat" may be work, so it doesn't stand apart. Nor does an
  // order about what is held that the user went on after: it may be the start of
  // something else.
  take(): Utterance[] {
    const parts = this.parts.splice(0);
    if (!parts.length) return [];
    const all = joined(parts);
    if (parts.length < 2 || parseCommand(all.text) || orderIn(all)) return [all];
    const whole: Utterance[][] = [[]];
    for (const part of parts) {
      const command = parseCommand(part.text);
      const order = part === parts.at(-1) ? orderIn(part) : undefined;
      if ((command && !(command.do === "switch" && command.loose)) || (order && !order.loose)) whole.push([part], []);
      else whole.at(-1)!.push(part);
    }
    return whole.filter(some => some.length).map(joined);
  }

  hold(words: Words) {
    this.held.push(words);
  }

  // release gives up what was held back, to be said or left on screen.
  release(): Words[] {
    return this.held.splice(0);
  }
}
