import { VoiceChatError, type ChatState, type FollowEvent, type NewChat, type Prompt, type VoiceChat } from "../src/voice/voice_chat.ts";

interface Saved {
  cursor?: string;
  // Every message given by follow, and what a player would have spoken.
  given: string[];
  spoken: string[];
}

// Stands in for the voice UI inside the page. It keeps only what that UI
// would across a reload: the cursor, saved before anything is spoken.
export class Rig {
  readonly chat: VoiceChat;
  private readonly events = new Map<string, FollowEvent[]>();
  private readonly stops = new Map<string, () => void>();

  constructor(chat: VoiceChat) {
    this.chat = chat;
  }

  saved(id: string): Saved {
    const saved: Saved = JSON.parse(sessionStorage.getItem("voice/" + id) ?? '{"given":[],"spoken":[]}');
    return saved;
  }

  private save(id: string, event: Exclude<FollowEvent, { kind: "status" }>) {
    const { given, spoken } = this.saved(id);
    const replies = event.kind === "update" ? event.messages : [];
    sessionStorage.setItem("voice/" + id, JSON.stringify({
      cursor: event.cursor, given: given.concat(replies.map(m => m.id)),
      spoken: spoken.concat(replies.filter(m => m.role === "assistant").map(m => m.id)),
    }));
  }

  async follow(id: string) {
    const cursor = this.saved(id).cursor ?? (await this.chat.open(id)).cursor;
    const events: FollowEvent[] = [];
    this.events.set(id, events);
    this.stops.set(id, this.chat.follow(id, cursor, event => {
      events.push(event);
      if (event.kind !== "status") this.save(id, event);
    }));
  }

  leave(id: string) {
    this.stops.get(id)?.();
  }

  log(id: string) {
    return this.events.get(id) ?? [];
  }

  status(id: string) {
    return this.log(id).findLast(event => event.kind === "status")?.status;
  }

  state(id: string) {
    return this.log(id).findLast(event => event.kind !== "status")?.chat;
  }

  create(chat: NewChat): Promise<ChatState | string> {
    return this.chat.create(chat).catch(failure);
  }

  // As the page names a chat by itself.
  name(chat: string, title: string): Promise<ChatState | string> {
    return this.chat.rename(chat, title, { ifUnnamed: true }).catch(failure);
  }

  async send(prompt: Prompt) {
    try {
      return (await this.chat.send(prompt)).message;
    } catch (error) {
      return failure(error);
    }
  }
}

function failure(error: unknown) {
  if (!(error instanceof VoiceChatError)) throw error;
  return error.outcome + ": " + error.reason;
}

declare global {
  interface Window {
    voice: Rig;
  }
}
