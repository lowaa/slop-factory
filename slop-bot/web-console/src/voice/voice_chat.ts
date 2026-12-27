// What the voice UI needs from a conversation service. It names no transport,
// so that a proxy can replace the direct connection. IDs and cursors are
// opaque strings, which the UI can keep in browser storage.

interface ChatScope {
  kind: string;
  target: string;
}

interface ChatSettings {
  harness: string;
  model: string;
  effort: string;
  mode: string;
}

export interface ChatState {
  id: string;
  title: string;
  // The title only stands in for a name.
  unnamed: boolean;
  scope: ChatScope;
  settings: ChatSettings;
  // When something last came. Only good for telling whether it has changed.
  activity: string;
  // When it was made.
  created: string;
  archived: boolean;
  working: boolean;
  // The turn to name when queueing, steering or cancelling.
  turn?: string;
  canSteer: boolean;
  // Prompts waiting behind the current turn. Cancelling it drops them.
  queued: string[];
  // An idle chat with history that can't resume needs the user to choose
  // "continue", which starts a new session from an excerpt.
  resumable: boolean;
  workspaceUnavailable: boolean;
}

export interface VoiceMessage {
  id: string;
  role: string;
  text: string;
  sentAt: string;
  // Prompts only: the ID given to send.
  requestId?: string;
  // The turn a reply came from, a prompt started, or a steer or join was aimed at.
  turn?: string;
}

export interface Snapshot {
  chat: ChatState;
  messages: VoiceMessage[];
  cursor: string;
}

export type Prompt = { chat: string; requestId: string; text: string } & (
  { action: "start" | "continue" } | { action: "queue" | "steer"; turn: string }
  // More of the prompt that turn names, which is running or queued.
  | { action: "join"; turn: string }
);

export interface NewChat {
  requestId: string;
  title: string;
  // As in ChatState.
  unnamed?: boolean;
  scope: ChatScope;
  // The service's own choices without it.
  settings?: ChatSettings;
}

export interface ChatQuery {
  search?: string;
  page?: string;
  // The most recently active first, in place of the newest.
  recent?: boolean;
  scope?: ChatScope;
  // At most 100.
  size?: number;
}

export type FollowEvent =
  // "live" means every message sent before this connection has been given:
  // those since the last "live" were missed, and any that follow are new.
  | { kind: "status"; status: "connecting" | "live" | "reconnecting" | "offline" | "unavailable" }
  // Messages after the cursor, each given once. Often none, only the state.
  | ({ kind: "update" } & Snapshot)
  // The cursor expired. This replaces what the UI has, and is never spoken.
  | ({ kind: "history" } & Snapshot);

export interface VoiceChat {
  list(query: ChatQuery, signal?: AbortSignal): Promise<{ chats: ChatState[]; next?: string }>;
  open(chat: string, signal?: AbortSignal): Promise<Snapshot>;
  // The first messages it still has, in order.
  beginning(chat: string): Promise<VoiceMessage[]>;
  // As with send: after an "unknown" outcome, the same again makes no second.
  create(chat: NewChat): Promise<ChatState>;
  // The same again does no harm. ifUnnamed: only a chat that nobody has named
  // meanwhile, or it is refused as "changed".
  rename(chat: string, title: string, options?: { ifUnnamed: boolean }): Promise<ChatState>;
  // Never retried here. After an "unknown" outcome, send the same prompt
  // again unchanged: it is accepted once however often it is sent.
  send(prompt: Prompt): Promise<{ message: string }>;
  // Reconnects by itself until the returned function is called, which leaves
  // the chat's work running. Save each cursor before speaking its messages:
  // an interruption can then lose a spoken reply but never repeat one.
  follow(chat: string, cursor: string, listen: (event: FollowEvent) => void): () => void;
  // The only call that stops work, and only the named turn's.
  cancel(chat: string, turn: string): Promise<"cancelled" | "not_running">;
}

type Reason = "invalid" | "missing" | "busy" | "changed" | "conflict" | "unreachable";

export class VoiceChatError extends Error {
  readonly outcome: "refused" | "unknown";
  readonly reason: Reason;

  constructor(outcome: "refused" | "unknown", reason: Reason, cause?: unknown) {
    super(`Chat request ${outcome}: ${reason}`, { cause });
    this.name = "VoiceChatError";
    this.outcome = outcome;
    this.reason = reason;
  }
}
