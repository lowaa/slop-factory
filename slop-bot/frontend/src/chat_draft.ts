import type { Media } from "../../webapi/gen/slopbot/web/v1/media_pb";
import { reference, upload, type Input } from "./uploads";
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
  artifacts: ReturnType<typeof reference>[];
}

interface State {
  inputs: Input[];
  dictated?: boolean;
  text: string;
  busy?: boolean;
  retry?: Attempt;
  error?: string;
}

// The request may finish while another conversation or a different view is mounted.
export class Draft {
  readonly id: bigint;
  readonly bookmark: Bookmark = {};
  private state: State = { text: "", inputs: [] };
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
    this.state = { dictated: !!state.text && this.state.dictated, ...state };
    for (const notify of this.listeners) notify();
  }

  dictate = (text: string) => {
    if (!this.state.busy) this.update({ text, dictated: true, inputs: this.state.inputs });
  };

  edit = (text: string) => {
    if (!this.state.busy) this.update({ text, inputs: this.state.inputs });
  };

  remove(key: string) {
    if (this.state.busy) return;
    this.update({ text: this.state.text, inputs: this.state.inputs.filter(input => input.key !== key) });
  }

  attach(item: Media) {
    const { text, inputs, busy } = this.state;
    if (busy || inputs.length >= 8 || inputs.some(input => "item" in input && input.item.id === item.id)) return false;
    this.update({ text, inputs: [...inputs, { key: item.id, item }] });
    return true;
  }

  add(files: FileList) {
    if (this.state.busy) return;
    if (files.length + this.state.inputs.length > 8) {
      this.update({ ...this.state, error: "Choose up to eight files per message." });
      return;
    }
    for (const file of files) this.start(file, newRequestId());
  }

  retryUpload(key: string) {
    const input = this.state.inputs.find(entry => entry.key === key);
    if (input && "file" in input && input.error) this.start(input.file, key);
  }

  private start(file: File, key: string) {
    upload(file, key, next => {
      const { text, inputs } = this.state;
      const index = inputs.findIndex(input => input.key === key);
      this.update({ text, inputs: index < 0 ? [...inputs, next] : inputs.with(index, next) });
    });
  }

  ready() {
    const { text, busy, inputs } = this.state;
    return !busy && !!(text.trim() || inputs.length) && inputs.every(input => "item" in input);
  }

  async send(action: PromptAction, turnId: bigint, refresh: () => void, context = "") {
    if (!this.ready()) return;
    const { text, retry, inputs } = this.state;
    const artifacts = inputs.flatMap(input => "item" in input ? [reference(input.item)] : []);
    const attempt = retry ?? { id: this.id, text: context + text, turnId, action, artifacts, requestId: newRequestId() };
    this.update({ text, inputs, busy: true });
    try {
      await chats.sendPrompt(attempt, { timeoutMs });
      this.update({ text: "", inputs: [] });
    } catch (error) {
      const code = ConnectError.from(error).code;
      const steer = code === Code.FailedPrecondition && attempt.action === PromptAction.STEER;
      const refused = !steer && [Code.FailedPrecondition, Code.InvalidArgument, Code.NotFound, Code.ResourceExhausted].includes(code);
      const notice = steer ? "Steer not confirmed. Retry targets only the original turn. Edit to start a separate request." : problem(error);
      this.update({ text, inputs, error: notice, retry: refused ? undefined : attempt });
      if (code === Code.FailedPrecondition) refresh();
    }
  }
}

export class ChatMemory {
  private drafts = new Map<string, Draft>();

  private generation?: string;

  forChat(id: bigint, ask = "", generation?: string) {
    if (this.generation !== generation) {
      for (const draft of this.drafts.values()) draft.bookmark.paused = undefined;
      this.generation = generation;
    }
    const key = id + "/" + ask;
    let draft = this.drafts.get(key);
    if (!draft) {
      draft = new Draft(id);
      this.drafts.set(key, draft);
    }
    return draft;
  }
}
