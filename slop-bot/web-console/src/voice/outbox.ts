import type { Doubt } from "@slop-factory/voice";
import { newRequestId } from "../request_id";
import { isNumber } from "./phrases";
import type { SpokenRequest } from "./spoken_request";
import type { Spoken, Submitted } from "./turn_times";
import { VoiceChatError, type ChatState, type Prompt, type Snapshot } from "./voice_chat";

export type ChatName = Pick<ChatState, "id" | "title">;

// What was said, for the chat that was open when it was.
export interface Utterance {
  chat: ChatName;
  text: string;
  doubts: Doubt[];
  // Without it, it was typed.
  spoken?: Spoken;
  // What it is part of, hands-free.
  request?: SpokenRequest;
  // The newest that was held back as it began, hands-free, by its key.
  held?: number;
  // It had hardly any speech in it, quieter than the user's, hands-free.
  scrap?: boolean;
  // There was as much speech in it as in a "yes" that is taken for one, hands-free.
  enough?: boolean;
  // It is a word alone, sure enough for an answer that is expected, though unclear.
  sure?: boolean;
  // It is several utterances, said one after the other.
  joined?: boolean;
}

// Why something said isn't sent by itself. doubts: it may have been misheard,
// or is hard to undo. moved: the page has since moved to another chat.
// continue: the agent's session is gone. refused: it wasn't sent. unknown: it
// may have been.
type Why = "doubts" | "moved" | "continue" | "refused" | "unknown";

export interface Question extends Utterance {
  key: number;
  why: Why;
  // It can be answered by voice. Otherwise only on screen.
  aloud: boolean;
  // After a refusal.
  reason?: VoiceChatError["reason"];
}

interface Pending extends Utterance {
  key: number;
  // The page had moved on before it was written down.
  stray: boolean;
  // The user has read the text and wants it sent.
  read: boolean;
  // The user has agreed to a new session.
  continuing: boolean;
  // The user was asked about it, or about what it is behind.
  waited: boolean;
  // When the prompt was first sent, by performance.now().
  sentAt?: number;
  // As it was sent. While its outcome is unknown, only this may be sent again.
  prompt?: Prompt;
  asking?: { why: Why; aloud: boolean; reason?: VoiceChatError["reason"] };
}

export interface Delivery {
  chat: string;
  message: string;
  submitted?: Submitted;
  request?: SpokenRequest;
  // It was added to an earlier part of the request, which hadn't ended.
  joins: boolean;
}

export interface OutboxPorts {
  selected: () => string | undefined;
  // fresh: ask the daemon, as what the page knows was out of date.
  look: (chat: string, fresh: boolean) => Promise<Pick<Snapshot, "chat" | "cursor">>;
  send: (prompt: Prompt) => Promise<{ message: string }>;
  // A prompt is about to be sent to a chat that had got as far as cursor.
  sending: (prompt: Prompt, cursor: string) => void;
  // Nobody wonders any longer whether that one arrived.
  settled: (requestId: string) => void;
  delivered: (delivery: Delivery) => void;
  changed: () => void;
}

const begun = (cursor: string) => cursor !== "" && cursor !== "0";

// corrected is a question with another number in place of the one in doubt, if it
// has just one.
export function corrected({ why, text, doubts }: Pick<Question, "why" | "text" | "doubts">, id: string): Pick<Question, "text" | "doubts"> | undefined {
  const wrong = doubts.filter(doubt => isNumber(doubt.words));
  if (why !== "doubts" || wrong.length !== 1) return undefined;
  // Slop Voice gives the words as they are in the text, with no marks but
  // those inside a number.
  const literal = wrong[0].words.replaceAll(".", String.raw`\.`);
  const at = new RegExp(`(?<![\\p{L}\\d#])${literal}(?![\\p{L}\\d])`, "v");
  if (!at.test(text)) return undefined;
  const words = wrong[0].words.startsWith("#") ? "#" + id : id;
  return { text: text.replace(at, words), doubts: [...doubts.filter(doubt => !isNumber(doubt.words)), { words, reason: "corrected" }] };
}

// Outbox sends what was said, in the order it was said to each chat, one at a
// time. What needs the user holds up the rest of that chat's, and waits there
// for them. Its text is only ever in memory.
export class Outbox {
  private readonly ports: OutboxPorts;
  private readonly lanes = new Map<string, Pending[]>();
  private readonly busy = new Set<string>();
  private keys = 0;

  constructor(ports: OutboxPorts) {
    this.ports = ports;
  }

  // The open chat's question, or one about what was said to a chat that the
  // user had left by then.
  get question(): Question | undefined {
    const strays = [...this.lanes.values()].find(lane => lane[0].asking && lane.some(({ stray }) => stray));
    const item = strays?.[0] ?? this.lanes.get(this.ports.selected() ?? "")?.[0];
    if (!item?.asking) return undefined;
    const { key, chat, text, doubts, asking } = item;
    return { key, chat, text, doubts, ...asking };
  }

  get sending() {
    return this.busy.has(this.ports.selected() ?? "");
  }

  // waits reports whether a chat has a question for the user.
  waits(chat: string) {
    return !!this.lanes.get(chat)?.[0].asking;
  }

  // read: the user has seen the text and asked for it to be sent.
  add(utterance: Utterance, read = false) {
    const { id } = utterance.chat;
    const stray = id !== this.ports.selected();
    const lane = this.lanes.get(id) ?? [];
    lane.push({ ...utterance, key: ++this.keys, stray, read, continuing: false, waited: read || !!lane[0]?.asking });
    this.lanes.set(id, lane);
    this.advance(id);
  }

  // takeBack gives what of a request isn't on its way yet, and forgets it. A
  // question about its words goes too: they weren't all of them.
  takeBack(request: SpokenRequest): Utterance[] {
    const { id } = request.chat;
    const lane = this.lanes.get(id) ?? [];
    const idle = lane.filter((item, at) => item.request === request && !item.prompt && !(at === 0 && this.busy.has(id)));
    if (idle.length) this.remove(id, ...idle);
    return idle.map(({ chat, text, doubts, spoken }) => ({ chat, text, doubts, spoken }));
  }

  // has reports whether any of a request is still to be sent.
  has(request: SpokenRequest) {
    return !!this.lanes.get(request.chat.id)?.some(item => item.request === request);
  }

  // asks reports whether the open question is about a request.
  asks(request: SpokenRequest) {
    const item = this.lanes.get(request.chat.id)?.[0];
    return !!item?.asking && item.request === request;
  }

  // answer sends what was asked about, as the user has left it.
  answer(key: number, text: string) {
    const item = this.asked(key);
    if (!item || !text.trim()) return;
    if (item.asking!.why === "continue") item.continuing = true;
    if (item.asking!.why !== "unknown") item.text = text.trim();
    item.read = true;
    item.asking = undefined;
    this.advance(item.chat.id);
  }

  // revise keeps what the user has typed, for an answer given by voice.
  revise(key: number, text: string) {
    const item = this.asked(key);
    if (!item || item.asking!.why === "unknown") return;
    item.text = text;
    this.ports.changed();
  }

  // correct puts another number in place of the one in doubt, and asks again:
  // that one may have been misheard too.
  correct(key: number, id: string) {
    const item = this.asked(key);
    const now = item && corrected({ ...item, why: item.asking!.why }, id);
    if (!now) return;
    Object.assign(item, now);
    this.ports.changed();
  }

  discard(key: number) {
    const item = this.asked(key);
    if (item) this.remove(item.chat.id, item);
  }

  // hush leaves what is being asked to be answered on screen alone.
  hush() {
    for (const [{ asking }] of this.lanes.values()) if (asking) asking.aloud = false;
    this.ports.changed();
  }

  // stored is a prompt that the chat turns out to have, whatever became of
  // the answer to it.
  stored(requestId: string, message: string) {
    const item = [...this.lanes.values()].flat().find(({ prompt }) => prompt?.requestId === requestId);
    if (item) this.settle(item, message);
  }

  private asked(key: number) {
    for (const [item] of this.lanes.values()) if (item.key === key && item.asking) return item;
    return undefined;
  }

  // remove takes out all of the items before the chat goes on: the next in it
  // may be one of them.
  private remove(id: string, ...items: Pending[]) {
    for (const item of items) this.unsend(item);
    const rest = this.lanes.get(id)?.filter(item => !items.includes(item)) ?? [];
    if (rest.length) this.lanes.set(id, rest);
    else this.lanes.delete(id);
    this.advance(id);
  }

  // unsend drops the prompt as it was sent.
  private unsend(item: Pending) {
    if (item.prompt) this.ports.settled(item.prompt.requestId);
    item.prompt = undefined;
  }

  private advance(chat: string) {
    const item = this.lanes.get(chat)?.[0];
    if (item && !item.asking && !this.busy.has(chat)) {
      const why = item.read ? undefined : item.doubts.length ? "doubts" : item.stray ? "moved" : undefined;
      if (why) this.ask(item, { why, aloud: true });
      else void this.deliver(item);
    }
    this.ports.changed();
  }

  private ask(item: Pending, asking: NonNullable<Pending["asking"]>) {
    item.asking = asking;
    // What has been sent is only wondered about.
    for (const held of this.lanes.get(item.chat.id) ?? []) held.waited ||= !held.prompt;
  }

  private async deliver(item: Pending) {
    const { id } = item.chat;
    this.busy.add(id);
    const asking = await this.attempt(item);
    this.busy.delete(id);
    if (asking) this.ask(item, { ...asking, aloud: false });
    this.advance(id);
  }

  // attempt returns what to ask the user, if it wasn't sent for certain.
  private async attempt(item: Pending, fresh = false): Promise<Omit<NonNullable<Pending["asking"]>, "aloud"> | undefined> {
    try {
      if (!item.prompt) {
        item.prompt = await this.compose(item, fresh);
        if (!item.prompt) return { why: "continue" };
        item.sentAt = performance.now();
      }
      this.settle(item, (await this.ports.send(item.prompt)).message);
      return undefined;
    } catch (error) {
      const { outcome, reason } = error instanceof VoiceChatError ? error : new VoiceChatError("unknown", "unreachable", error);
      // Nothing was sent if there was nothing yet to send.
      if (outcome === "unknown" && item.prompt) return { why: "unknown" };
      this.unsend(item);
      // Such as a turn that ended as this was sent. Look again, once.
      if (reason === "changed" && !fresh) return this.attempt(item, true);
      return { why: "refused", reason };
    }
  }

  private async compose({ chat, text, continuing, request }: Pending, fresh: boolean): Promise<Prompt | undefined> {
    const earlier = request?.prompts ?? [];
    // The page may not have been told yet of a turn that it began just now.
    const now = await this.ports.look(chat.id, fresh || earlier.length > 0);
    const { working, turn, resumable, queued } = now.chat;
    if (working && !turn) throw new VoiceChatError("refused", "changed");
    if (!working && !resumable && begun(now.cursor) && !continuing) return undefined;
    const common = { chat: chat.id, text, requestId: newRequestId() };
    const joins = working && [turn!, ...queued].find(id => earlier.includes(id));
    const prompt: Prompt = joins ? { ...common, action: "join", turn: joins }
      : working ? { ...common, action: "queue", turn: turn! }
      : { ...common, action: resumable || !begun(now.cursor) ? "start" : "continue" };
    this.ports.sending(prompt, now.cursor);
    return prompt;
  }

  private settle(item: Pending, message: string) {
    if (!this.lanes.get(item.chat.id)?.includes(item)) return;
    const { chat, spoken, sentAt, waited, request, prompt } = item;
    this.ports.delivered({
      chat: chat.id, message, request, joins: prompt?.action === "join",
      submitted: spoken && sentAt !== undefined ? { spoken, at: sentAt, waited } : undefined,
    });
    this.remove(chat.id, item);
  }
}
