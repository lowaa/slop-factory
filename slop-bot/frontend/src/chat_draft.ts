import { newRequestId } from "./request_id";
import { Code, ConnectError } from "@connectrpc/connect";
import { PromptAction } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { chats, problem, timeoutMs } from "./chat_api";
import type { Bookmark } from "./transcript_reader";

interface Attempt {
  id: bigint;
  text: string;
  action: PromptAction;
  turnId: bigint;
  requestId: string;
}

interface State {
  text: string;
  busy?: boolean;
  retry?: Attempt;
  error?: string;
}

// The request may finish while another conversation or a different view is mounted.
export class Draft {
  readonly id: bigint;
  readonly bookmark: Bookmark = {};
  private state: State = { text: "" };
  private listeners = new Set<() => void>();

  constructor(id: bigint) {
    this.id = id;
  }

  snapshot = () => this.state;

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  private update(state: State) {
    this.state = state;
    for (const notify of this.listeners) notify();
  }

  edit = (text: string) => {
    if (!this.state.busy) this.update({ text });
  };

  async send(action: PromptAction, turnId: bigint, refresh: () => void, context = "") {
    const { text, busy, retry } = this.state;
    if (busy || !text.trim()) return;
    const attempt = retry ?? { id: this.id, text: context + text, turnId, action, requestId: newRequestId() };
    this.update({ text, busy: true });
    try {
      await chats.sendPrompt(attempt, { timeoutMs });
      this.update({ text: "" });
    } catch (error) {
      const code = ConnectError.from(error).code;
      const steer = code === Code.FailedPrecondition && attempt.action === PromptAction.STEER;
      const refused = !steer && [Code.FailedPrecondition, Code.InvalidArgument, Code.NotFound, Code.ResourceExhausted].includes(code);
      const notice = steer ? "Steer not confirmed. Retry targets only the original turn. Edit to start a separate request." : problem(error);
      this.update({ text, error: notice, retry: refused ? undefined : attempt });
      if (code === Code.FailedPrecondition) refresh();
    }
  }
}

export class ChatMemory {
  private drafts = new Map<string, Draft>();

  forChat(id: bigint, ask = "") {
    const key = id + "/" + ask;
    let draft = this.drafts.get(key);
    if (!draft) {
      draft = new Draft(id);
      this.drafts.set(key, draft);
    }
    return draft;
  }
}
