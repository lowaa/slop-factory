import { Code, ConnectError, type Client } from "@connectrpc/connect";
import { PromptAction, type Chat, type ChatMessage, type ChatService, type FollowChatResponse } from "../../../webapi/gen/slopbot/web/v1/chat_pb";
import { refused, timeoutMs } from "../chat_api";
import { Reconnector, type Heard } from "../reconnector";
import { VoiceChatError, type ChatQuery, type ChatState, type FollowEvent, type NewChat, type Prompt, type Snapshot, type VoiceChat, type VoiceMessage } from "./voice_chat";

type Service = Client<typeof ChatService>;

const pageSize = 32;
// Enough to find something to name a chat by after a slow start.
const mostOfBeginning = 10 * pageSize;

const actions = {
  start: PromptAction.SEND, continue: PromptAction.CONTINUE,
  queue: PromptAction.QUEUE, steer: PromptAction.STEER, join: PromptAction.JOIN,
};

const reasons = new Map<Code, VoiceChatError["reason"]>([
  [Code.InvalidArgument, "invalid"], [Code.NotFound, "missing"], [Code.ResourceExhausted, "busy"],
  [Code.FailedPrecondition, "changed"], [Code.AlreadyExists, "conflict"],
]);

function failure(error: unknown, action: PromptAction = PromptAction.UNSPECIFIED) {
  const { code } = ConnectError.from(error);
  const rejected = code === Code.AlreadyExists || refused(error, action);
  return new VoiceChatError(rejected ? "refused" : "unknown", reasons.get(code) ?? "unreachable", error);
}

function parse(value: string) {
  return /^\d{1,19}$/.test(value) ? BigInt(value) : undefined;
}

function identifier(value: string) {
  const id = parse(value);
  if (!id) throw new VoiceChatError("refused", "invalid");
  return id;
}

function chatState(chat: Chat): ChatState {
  const { title, unnamed, archived, live, canSteer, workspaceUnavailable, activity } = chat;
  const { harness = "", model = "", effort = "", mode = "" } = chat.settings ?? {};
  return {
    id: String(chat.id), title, unnamed, archived, canSteer, workspaceUnavailable, activity, created: chat.createdAt,
    settings: { harness, model, effort, mode },
    scope: { kind: chat.scope?.kind ?? "", target: chat.scope?.target ?? "" },
    working: live, turn: chat.turnId ? String(chat.turnId) : undefined,
    queued: chat.queued.map(String), resumable: chat.nativeResume,
  };
}

function voiceMessage(message: ChatMessage): VoiceMessage {
  const { id, role, body, sentAt, requestId, action } = message;
  // A prompt that starts a turn gives it its own ID. The wire's turn ID on a
  // queued one is the turn it waited for.
  const starts = role === "user" && action !== PromptAction.STEER && action !== PromptAction.JOIN;
  const turn = starts ? id : message.turnId;
  return {
    id: String(id), role, text: body, sentAt,
    requestId: requestId || undefined, turn: turn ? String(turn) : undefined,
  };
}

function snapshot(id: bigint, page: { chat?: Chat; messages: ChatMessage[]; cursor: bigint }): Snapshot {
  if (page.chat?.id !== id) throw new Error("Unexpected conversation");
  return { chat: chatState(page.chat), messages: page.messages.map(voiceMessage), cursor: String(page.cursor) };
}

// One chat's subscription. The cursor moves before the listener is called, so
// that nothing is given twice even if the listener throws.
class Follower {
  private readonly service: Service;
  private readonly id: bigint;
  private readonly listen: (event: FollowEvent) => void;
  private cursor?: bigint;
  private connected = false;

  constructor(service: Service, id: bigint, cursor: string, listen: (event: FollowEvent) => void) {
    this.service = service;
    this.id = id;
    this.cursor = parse(cursor);
    this.listen = listen;
  }

  start() {
    // Replies are heard, so they must arrive while another tab is in front.
    return new Reconnector({
      read: (signal, heard) => this.read(signal, heard),
      status: status => {
        if (status === "offline") this.status("offline");
        else this.status(status === "lost" || this.connected ? "reconnecting" : "connecting");
      },
      failed: error => this.failed(error),
    }, { background: true }).watch();
  }

  private status(status: Extract<FollowEvent, { kind: "status" }>["status"]) {
    this.listen({ kind: "status", status });
  }

  private failed(error: unknown) {
    const { code } = ConnectError.from(error);
    if (code === Code.OutOfRange) {
      this.cursor = undefined;
      return "restart";
    }
    if (code !== Code.NotFound) return "retry";
    this.status("unavailable");
    return "stop";
  }

  // The newest message when connecting divides those missed from those new.
  private async head(signal: AbortSignal) {
    const fresh = this.cursor === undefined;
    const page = await this.service.getChat({ id: this.id, pageSize: fresh ? pageSize : 1 }, { signal, timeoutMs });
    if (fresh && !signal.aborted) {
      const history = snapshot(this.id, page);
      this.cursor = page.cursor;
      this.listen({ kind: "history", ...history });
    }
    return page.cursor;
  }

  private async read(signal: AbortSignal, heard: Heard) {
    const head = await this.head(signal);
    if (signal.aborted) return false;
    let live = false;
    heard.expect();
    for await (const batch of this.service.followChat({ id: this.id, after: this.cursor }, { signal })) {
      if (signal.aborted) return false;
      heard.batch();
      this.connected = true;
      if (live) {
        this.deliver(batch);
        continue;
      }
      this.deliver(batch, id => id <= head);
      // An empty batch means the end too, if a purge took the newest message.
      if ((batch.messages.length && batch.cursor < head) || signal.aborted) continue;
      live = true;
      this.status("live");
      if (batch.cursor > this.cursor! && !signal.aborted) this.deliver(batch);
    }
    return false;
  }

  private deliver(batch: FollowChatResponse, wanted: (id: bigint) => boolean = () => true) {
    const messages = batch.messages.filter(({ id }) => id > this.cursor! && wanted(id));
    this.cursor = messages.at(-1)?.id ?? this.cursor!;
    this.listen({ kind: "update", ...snapshot(this.id, { chat: batch.chat, messages, cursor: this.cursor }) });
  }
}

// Calls Console's ChatService from the browser.
export class DirectChat implements VoiceChat {
  private readonly service: Service;

  constructor(service: Service) {
    this.service = service;
  }

  async list({ search, page, recent, scope, size = pageSize }: ChatQuery, signal?: AbortSignal) {
    try {
      const { chats, nextPageToken } = await this.service.listChats({ search, pageToken: page, pageSize: size, recent, scope }, { signal, timeoutMs });
      return { chats: chats.map(chatState), next: nextPageToken || undefined };
    } catch (error) {
      throw failure(error);
    }
  }

  async create(wanted: NewChat) {
    try {
      const { chat } = await this.service.createChat(wanted, { timeoutMs });
      if (!chat) throw new Error("No conversation in the answer");
      return chatState(chat);
    } catch (error) {
      throw failure(error);
    }
  }

  async rename(chat: string, title: string, { ifUnnamed } = { ifUnnamed: false }) {
    const id = identifier(chat);
    try {
      const { chat: renamed } = await this.service.updateChat({ id, title, ifUnnamed }, { timeoutMs });
      if (!renamed) throw new Error("No conversation in the answer");
      return chatState(renamed);
    } catch (error) {
      throw failure(error);
    }
  }

  async beginning(chat: string) {
    const id = identifier(chat);
    const enough = new AbortController();
    const first: VoiceMessage[] = [];
    try {
      for await (const { messages } of this.service.followChat({ id }, { signal: enough.signal, timeoutMs })) {
        first.push(...messages.map(voiceMessage));
        // A batch that isn't full has the last there is by now.
        if (messages.length < pageSize || first.length >= mostOfBeginning) break;
      }
      return first;
    } catch (error) {
      throw failure(error);
    } finally {
      enough.abort();
    }
  }

  async open(chat: string, signal?: AbortSignal) {
    const id = identifier(chat);
    try {
      return snapshot(id, await this.service.getChat({ id, pageSize }, { signal, timeoutMs }));
    } catch (error) {
      throw failure(error);
    }
  }

  async send(prompt: Prompt) {
    const { requestId, text } = prompt;
    const id = identifier(prompt.chat);
    const turnId = "turn" in prompt ? identifier(prompt.turn) : 0n;
    const action = actions[prompt.action];
    try {
      const { messageId } = await this.service.sendPrompt({ id, requestId, text, action, turnId }, { timeoutMs });
      return { message: String(messageId) };
    } catch (error) {
      throw failure(error, action);
    }
  }

  follow(chat: string, cursor: string, listen: (event: FollowEvent) => void) {
    return new Follower(this.service, identifier(chat), cursor, listen).start();
  }

  async cancel(chat: string, turn: string) {
    const id = identifier(chat);
    const turnId = identifier(turn);
    try {
      await this.service.stopTurn({ id, turnId }, { timeoutMs });
      return "cancelled";
    } catch (error) {
      if (ConnectError.from(error).code === Code.FailedPrecondition) return "not_running";
      throw failure(error);
    }
  }
}
