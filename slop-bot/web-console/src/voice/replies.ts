import type { ChatState, VoiceMessage } from "./voice_chat";

interface Awaited {
  last?: VoiceMessage;
  missed: boolean;
  // The last message was already given as progress.
  told: boolean;
}

export interface Heard {
  // What was said on the way in turns that go on or just ended.
  progress: VoiceMessage[];
  // The turns that are now over, by their reply. missed: it came while
  // disconnected.
  over: { reply: VoiceMessage; missed: boolean }[];
}

// Replies picks out what to read aloud: the last word of each turn that a
// prompt sent from here began, once. An agent's messages on the way there
// are its progress, and nothing that came while disconnected is either.
export class Replies {
  private readonly turns = new Map<string, Awaited>();

  expect(turn: string) {
    if (!this.turns.has(turn)) this.turns.set(turn, { missed: false, told: false });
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
    const over = [];
    for (const [turn, { last, missed }] of this.turns) {
      if (!last || (chat.working && chat.turn === turn)) continue;
      this.turns.delete(turn);
      over.push({ reply: last, missed });
    }
    return { progress, over };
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
