import type { Doubt } from "@slop-factory/voice";
import { newRequestId } from "../request_id";
import { VoiceChatError, type ChatState, type Prompt, type Snapshot } from "./voice_chat";

export type ChatName = Pick<ChatState, "id" | "title">;

// What was said, for the chat that was open when it was.
export interface Utterance {
  chat: ChatName;
  text: string;
  doubts: Doubt[];
}

// Why something said isn't sent by itself. doubts: it may have been misheard,
// or is hard to undo. moved: the page has since moved to another chat.
// continue: the agent's session is gone. refused: it wasn't sent. unknown: it
// may have been.
export type Why = "doubts" | "moved" | "continue" | "refused" | "unknown";

export interface Question extends Utterance {
  key: number;
  why: Why;
  // After a refusal.
  reason?: VoiceChatError["reason"];
}

interface Pending extends Utterance {
  key: number;
  // The user has read the text and wants it sent.
  read: boolean;
  // The user has agreed to a new session.
  continuing: boolean;
  // As it was sent. While its outcome is unknown, only this may be sent again.
  prompt?: Prompt;
  asking?: { why: Why; reason?: VoiceChatError["reason"] };
}

export interface OutboxPorts {
  selected: () => string | undefined;
  // fresh: ask the daemon, as what the page knows was out of date.
  look: (chat: string, fresh: boolean) => Promise<Pick<Snapshot, "chat" | "cursor">>;
  send: (prompt: Prompt) => Promise<{ message: string }>;
  delivered: (chat: string, message: string) => void;
  changed: () => void;
}

const begun = (cursor: string) => cursor !== "" && cursor !== "0";

// Outbox sends what was said, in the order it was said, one at a time. What
// needs the user holds up the rest. Its text is only ever in memory.
export class Outbox {
  private readonly ports: OutboxPorts;
  private readonly items: Pending[] = [];
  private busy = false;
  private keys = 0;

  constructor(ports: OutboxPorts) {
    this.ports = ports;
  }

  get question(): Question | undefined {
    const item = this.items.at(0);
    if (!item?.asking) return undefined;
    const { key, chat, text, doubts, asking } = item;
    return { key, chat, text, doubts, ...asking };
  }

  get sending() {
    return this.busy;
  }

  add(utterance: Utterance) {
    this.items.push({ ...utterance, key: ++this.keys, read: false, continuing: false });
    this.advance();
  }

  // answer sends what was asked about, as the user has left it.
  answer(key: number, text: string) {
    const item = this.asked(key);
    if (!item || !text.trim()) return;
    if (item.asking!.why === "continue") item.continuing = true;
    if (item.asking!.why !== "unknown") item.text = text.trim();
    item.read = true;
    item.asking = undefined;
    this.advance();
  }

  discard(key: number) {
    if (!this.asked(key)) return;
    this.items.shift();
    this.advance();
  }

  // stored is a prompt that the chat turns out to have, whatever became of
  // the answer to it.
  stored(requestId: string, message: string) {
    const item = this.items.find(({ prompt }) => prompt?.requestId === requestId);
    if (item) this.settle(item, message);
  }

  private asked(key: number) {
    const item = this.items.at(0);
    return item?.key === key && item.asking ? item : undefined;
  }

  private advance() {
    const item = this.items.at(0);
    if (item && !item.asking && !this.busy) {
      const why = item.read ? undefined : this.doubtful(item);
      if (why) item.asking = { why };
      else void this.deliver(item);
    }
    this.ports.changed();
  }

  private doubtful({ doubts, chat }: Pending): Why | undefined {
    if (doubts.length) return "doubts";
    return chat.id === this.ports.selected() ? undefined : "moved";
  }

  private async deliver(item: Pending) {
    this.busy = true;
    const asking = await this.attempt(item);
    this.busy = false;
    item.asking = asking;
    this.advance();
  }

  // attempt returns what to ask the user, if it wasn't sent for certain.
  private async attempt(item: Pending, fresh = false): Promise<Pending["asking"]> {
    try {
      item.prompt ??= await this.compose(item, fresh);
      if (!item.prompt) return { why: "continue" };
      this.settle(item, (await this.ports.send(item.prompt)).message);
      return undefined;
    } catch (error) {
      const { outcome, reason } = error instanceof VoiceChatError ? error : new VoiceChatError("unknown", "unreachable", error);
      // Nothing was sent if there was nothing yet to send.
      if (outcome === "unknown" && item.prompt) return { why: "unknown" };
      item.prompt = undefined;
      // Such as a turn that ended as this was sent. Look again, once.
      if (reason === "changed" && !fresh) return this.attempt(item, true);
      return { why: "refused", reason };
    }
  }

  private async compose({ chat, text, continuing }: Pending, fresh: boolean): Promise<Prompt | undefined> {
    const now = await this.ports.look(chat.id, fresh);
    const prompt = { chat: chat.id, text, requestId: newRequestId() };
    const { working, turn, resumable } = now.chat;
    if (working) {
      if (!turn) throw new VoiceChatError("refused", "changed");
      return { ...prompt, action: "queue", turn };
    }
    if (resumable || !begun(now.cursor)) return { ...prompt, action: "start" };
    return continuing ? { ...prompt, action: "continue" } : undefined;
  }

  private settle(item: Pending, message: string) {
    const at = this.items.indexOf(item);
    if (at < 0) return;
    this.items.splice(at, 1);
    this.ports.delivered(item.chat.id, message);
    this.advance();
  }
}
