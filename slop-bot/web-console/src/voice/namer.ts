import type { Opening } from "@slop-factory/voice";
import { nameFrom, saysWhat, takenNear } from "./naming";
import { VoiceChatError, type ChatState, type VoiceChat } from "./voice_chat";

export interface NamerPorts {
  chats: Pick<VoiceChat, "beginning" | "rename">;
  // The chats that a name is looked for in.
  recent: () => Promise<ChatState[]>;
  // Asks Slop Voice's model.
  suggest: (opening: Omit<Opening, "consents">, signal: AbortSignal) => Promise<string[]>;
  // Nobody is talking, and nothing is being said.
  idle: () => boolean;
  named: (chat: ChatState) => void;
}

// How many of a chat's first messages are tried, if the names that the
// earlier ones give are all taken.
const mostTried = 5;

// Namer gives a chat that has only a stand-in for a name one after what was
// first asked in it, once. It holds up nothing and reports nothing: a chat that
// it can't name stays as it is until the next thing is asked, or the page is
// opened again.
export class Namer {
  private readonly ports: NamerPorts;
  // Those in which something was just asked come before the others.
  private asked: string[] = [];
  private others: string[] = [];
  private under?: AbortController;

  constructor(ports: NamerPorts) {
    this.ports = ports;
  }

  // wanted is for something asked in a chat, which may be what to name it by.
  wanted({ id, unnamed }: ChatState) {
    if (!unnamed) return;
    if (!this.asked.includes(id)) this.asked.push(id);
    this.others = this.others.filter(other => other !== id);
    this.goOn();
  }

  // sweep names those that were left without a name, one after another.
  async sweep() {
    let all: ChatState[];
    try {
      all = await this.ports.recent();
    } catch {
      return;
    }
    this.others = all.filter(({ id, unnamed }) => unnamed && !this.asked.includes(id)).map(({ id }) => id);
    this.goOn();
  }

  // rest leaves the others for another time.
  rest() {
    this.others = [];
  }

  // giveWay lets go of the model, as something is waiting to be put into words.
  giveWay() {
    this.under?.abort();
  }

  goOn() {
    if (this.under) return;
    const hurried = this.asked.length > 0;
    if (!hurried && !(this.others.length && this.ports.idle())) return;
    const id = (hurried ? this.asked : this.others).shift()!;
    const under = new AbortController();
    this.under = under;
    void this.name(id, under.signal, hurried).then(done => { if (!done) this.others.push(id); }).finally(() => {
      this.under = undefined;
      this.goOn();
    });
  }

  // name reports whether it is done with a chat for now. hurried: whoever asked
  // is there, so its own words will do if the model has to give way.
  private async name(id: string, signal: AbortSignal, hurried: boolean): Promise<boolean> {
    const { chats, recent, named } = this.ports;
    try {
      const all = await recent();
      if (!all.some(chat => chat.id === id && chat.unnamed)) return true;
      const messages = await chats.beginning(id);
      const telling = messages.filter(({ role, text }) => role === "user" && saysWhat(text)).slice(0, mostTried);
      if (!telling.length) return true;
      const others = all.filter(chat => !chat.unnamed);
      for (const { text } of telling) {
        const suggested = await this.suggest(text, others, signal); // oxlint-disable-line no-await-in-loop -- the next only if this gives none
        if (signal.aborted && !hurried) return false;
        const name = nameFrom(suggested, text, others);
        if (!name) continue;
        named(await chats.rename(id, name, { ifUnnamed: true })); // oxlint-disable-line no-await-in-loop -- the last thing done
        return true;
      }
    } catch (error) {
      // Its first words are gone, it was named meanwhile, or nobody answers.
      if (!(error instanceof VoiceChatError)) throw error;
    }
    return true;
  }

  private async suggest(text: string, others: ChatState[], signal: AbortSignal) {
    if (signal.aborted) return [];
    try {
      return await this.ports.suggest({ asked: text, taken: takenNear(text, others) }, signal);
    } catch {
      return [];
    }
  }
}
