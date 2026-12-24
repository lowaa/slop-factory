import type { ChatState, VoiceMessage } from "./voice_chat";

interface Awaited {
  last?: VoiceMessage;
  missed: boolean;
}

// Replies picks out what to read aloud: the last word of each turn that a
// prompt sent from here began, once. An agent's messages on the way there
// aren't its reply, and nor is anything that came while disconnected.
export class Replies {
  private readonly turns = new Map<string, Awaited>();

  expect(turn: string) {
    if (!this.turns.has(turn)) this.turns.set(turn, { missed: false });
  }

  forget() {
    this.turns.clear();
  }

  // take returns the turns that are now over. A missed reply has no text.
  take(chat: ChatState, messages: VoiceMessage[], live: boolean): { text?: string }[] {
    for (const message of messages) {
      const awaited = message.turn && this.turns.get(message.turn);
      if (!awaited || !["assistant", "system"].includes(message.role)) continue;
      awaited.last = message;
      awaited.missed = !live;
    }
    const over = [];
    for (const [turn, { last, missed }] of this.turns) {
      if (!last || (chat.working && chat.turn === turn)) continue;
      this.turns.delete(turn);
      over.push(missed ? {} : { text: last.text });
    }
    return over;
  }
}
