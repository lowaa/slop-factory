import { insertAtCursor, wireImageInput } from "../attachments";
import { h } from "../dom";

// Resolves with a note for the user when the reply went somewhere other than
// the agent.
export type SendReply = (peer: string, text: string, ticket: string) => Promise<string | undefined>;

// The reply box of one conversation. It lives as long as the inbox does, so
// its draft and focus survive new messages and a look at another one.
export class ReplyComposer {
  readonly el: HTMLElement;
  // The conversation's ticket, once a message names it.
  ticket = "";
  private readonly peer: string;
  private readonly send: SendReply;
  private readonly input: HTMLInputElement;
  private readonly button: HTMLButtonElement;
  private readonly error: HTMLElement;
  private readonly note: HTMLElement;
  private uploads = 0;
  private sending = false;

  constructor(peer: string, send: SendReply) {
    this.peer = peer;
    this.send = send;
    this.input = h("input", {
      type: "text",
      class: "inbox__reply-input",
      "data-testid": "inbox-reply-input",
      placeholder: `Message ${peer}…`,
      "aria-label": `Message ${peer}`,
    });
    this.error = h("span", { class: "inbox__reply-error", "data-testid": "inbox-reply-error", role: "alert" });
    this.note = h("span", { class: "inbox__reply-note", "data-testid": "inbox-reply-note" });
    this.button = h("button", { type: "submit", class: "btn btn--small", "data-testid": "inbox-reply-send" });
    this.el = h(
      "form",
      {
        class: "inbox__reply inbox__reply--bottom",
        "data-testid": "inbox-reply",
        onsubmit: (event: Event) => {
          event.preventDefault();
          void this.submit();
        },
      },
      this.input,
      this.button,
      this.error,
      this.note,
    );
    wireImageInput(this.input, {
      ticket: () => this.ticket,
      insert: (markdown) => insertAtCursor(this.input, markdown, " "),
      onError: (message) => {
        this.error.textContent = message;
      },
      onUploading: (change) => {
        this.uploads += change;
        this.sync();
      },
    });
    this.sync();
  }

  focus(): void {
    this.input.focus();
  }

  clearNote(): void {
    this.note.textContent = "";
  }

  // Whether there is something here the user would miss.
  isInUse(): boolean {
    return Boolean(this.input.value.trim()) || this.uploads > 0 || this.sending || Boolean(this.note.textContent);
  }

  private sync(): void {
    this.button.disabled = this.sending || this.uploads > 0;
    this.button.textContent = this.uploads > 0 ? "Uploading…" : "Send";
  }

  private async submit(): Promise<void> {
    const draft = this.input.value;
    const text = draft.trim();
    if (!text || this.sending || this.uploads > 0) return;
    this.sending = true;
    this.error.textContent = "";
    this.clearNote();
    this.sync();
    try {
      const note = await this.send(this.peer, text, this.ticket);
      // Typed on while it was being sent: that is the next message.
      this.input.value = this.input.value.startsWith(draft) ? this.input.value.slice(draft.length) : this.input.value;
      this.note.textContent = note ?? "";
    } catch (error) {
      this.error.textContent = error instanceof Error ? error.message : "Couldn't send";
    } finally {
      this.sending = false;
      this.sync();
    }
  }
}
