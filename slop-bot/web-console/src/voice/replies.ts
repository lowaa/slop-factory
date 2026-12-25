import type { ChatState, VoiceMessage } from "./voice_chat";

interface Awaited {
  last?: VoiceMessage;
  missed: boolean;
  // The last message was already given as progress.
  told: boolean;
  // The prompts that joined it, which it takes in unless one gets a turn of
  // its own.
  joined: string[];
  // More was asked since, in a turn of its own.
  outdone: boolean;
}

export interface Heard {
  // What was said on the way in turns that go on or just ended.
  progress: VoiceMessage[];
  // The turns that are now over, by their reply. missed: it came while
  // disconnected. outdone: it answers only a part of what was asked, and a
  // later turn has the rest. joined: the prompts that it answers besides.
  over: { reply: VoiceMessage; missed: boolean; outdone: boolean; joined: string[] }[];
}

// Replies picks out what to read aloud: the last word of each turn that a
// prompt sent from here began, once. An agent's messages on the way there
// are its progress, and nothing that came while disconnected is either.
export class Replies {
  private readonly turns = new Map<string, Awaited>();

  expect(turn: string) {
    if (!this.turns.has(turn)) this.turns.set(turn, { missed: false, told: false, joined: [], outdone: false });
  }

  // expectMore is for a prompt that goes on from earlier ones. joins: it was
  // added to one that hadn't ended.
  expectMore(turn: string, earlier: readonly string[], joins: boolean) {
    this.expect(turn);
    for (const awaited of earlier.flatMap(id => this.turns.get(id) ?? [])) {
      if (joins) awaited.joined.push(turn);
      else awaited.outdone = true;
    }
  }

  awaits(turns: readonly string[]) {
    return turns.some(turn => this.turns.has(turn));
  }

  forget() {
    this.turns.clear();
  }

  // take sorts what came. The last message may be the reply, so it isn't
  // progress until another follows it, or settle is called.
  take(chat: ChatState, messages: VoiceMessage[], live: boolean): Heard {
    const progress: VoiceMessage[] = [];
    for (const message of messages) {
      const awaited = message.turn && this.turns.get(message.turn);
      if (!awaited || !["assistant", "system"].includes(message.role)) continue;
      if (awaited.last && !awaited.told && !awaited.missed) progress.push(awaited.last);
      awaited.last = message;
      awaited.missed = !live;
      awaited.told = false;
    }
    return { progress, over: this.ended(chat) };
  }

  private ended(chat: ChatState): Heard["over"] {
    const over = [];
    for (const [turn, { last, missed, joined, outdone }] of this.turns) {
      if (!last || (chat.working && chat.turn === turn)) continue;
      this.turns.delete(turn);
      const apart = joined.some(id => chat.turn === id || chat.queued.includes(id) || this.turns.get(id)?.last);
      if (!apart) for (const id of joined) this.turns.delete(id);
      over.push({ reply: last, missed, outdone: outdone || apart, joined: apart ? [] : joined });
    }
    return over;
  }

  // settle gives what nothing has followed for a while, as the agent goes on.
  settle(): VoiceMessage[] {
    const settled = [];
    for (const awaited of this.turns.values()) {
      if (!awaited.last || awaited.told || awaited.missed) continue;
      awaited.told = true;
      settled.push(awaited.last);
    }
    return settled;
  }
}
