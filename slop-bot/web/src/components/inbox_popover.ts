import { h } from "../dom";
import { markdownElement } from "../markdown";
import type { InboxMessage } from "../types";
import "./inbox_popover.scss";

function sender(message: InboxMessage): string {
  if (message.from === "user" && (message.kind === "system" || message.kind === "nudge")) return "slop-bot";
  return message.from || "slop-bot";
}

function when(at: string): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  const now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  return sameDay
    ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : d.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

export class InboxPopover {
  readonly el: HTMLElement;
  private readonly listEl: HTMLElement;
  private readonly closeBtn: HTMLButtonElement;
  private messages: InboxMessage[] = [];
  private openFlag = false;
  private loading = false;
  private error: string | null = null;
  private readonly onClose: () => void;
  private readonly onReply: (message: InboxMessage, text: string) => Promise<void>;
  private readonly drafts = new Map<number, string>();
  private signature = "";

  constructor(options: {
    onClose: () => void;
    onReply: (message: InboxMessage, text: string) => Promise<void>;
  }) {
    this.onClose = options.onClose;
    this.onReply = options.onReply;
    this.closeBtn = h(
      "button",
      { type: "button", class: "inbox__close", "data-testid": "inbox-close", "aria-label": "Close inbox", onclick: () => this.close() },
      "×",
    );
    this.listEl = h("div", { class: "inbox__list", "data-testid": "inbox-list" });
    this.el = h(
      "aside",
      { class: "inbox", "data-testid": "inbox", hidden: true, "aria-label": "Inbox" },
      h("header", { class: "inbox__head" }, h("strong", { text: "Inbox" }), this.closeBtn),
      this.listEl,
    );
  }

  isOpen(): boolean {
    return this.openFlag;
  }

  open(): void {
    this.openFlag = true;
    this.el.hidden = false;
    this.render();
  }

  close(): void {
    if (!this.openFlag) return;
    this.openFlag = false;
    this.el.hidden = true;
    this.loading = false;
    this.error = null;
    this.onClose();
  }

  show(messages: InboxMessage[]): void {
    const signature = messages.map((m) => `${m.id}:${m.status}`).join("|");
    if (signature === this.signature && !this.loading && !this.error) return;
    this.signature = signature;
    this.messages = messages;
    this.loading = false;
    this.error = null;
    this.render();
  }

  setLoading(loading: boolean): void {
    this.loading = loading;
    this.render();
  }

  setError(error: string): void {
    this.error = error;
    this.loading = false;
    this.render();
  }

  private replyForm(message: InboxMessage): HTMLElement {
    const input = h("input", {
      type: "text",
      class: "inbox__reply-input",
      "data-testid": "inbox-reply-input",
      placeholder: `Reply to ${sender(message)}…`,
      value: this.drafts.get(message.id) ?? "",
    });
    const error = h("span", { class: "inbox__reply-error" });
    const button = h(
      "button",
      { type: "submit", class: "btn btn--small", "data-testid": "inbox-reply-send" },
      "Send",
    );
    const form = h("form", { class: "inbox__reply", "data-testid": "inbox-reply" }, input, button, error);
    input.addEventListener("input", () => this.drafts.set(message.id, input.value));
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      const text = input.value.trim();
      if (!text) return;
      button.disabled = true;
      error.textContent = "";
      void this.onReply(message, text)
        .then(() => {
          this.drafts.delete(message.id);
          input.value = "";
          input.placeholder = "Sent";
          button.textContent = "Sent";
        })
        .catch((err: unknown) => {
          error.textContent = err instanceof Error ? err.message : "Couldn't send";
          button.disabled = false;
        });
    });
    return form;
  }

  private render(): void {
    const nodes: HTMLElement[] = [];
    if (this.error && this.messages.length === 0) {
      nodes.push(h("p", { class: "inbox__error", "data-testid": "inbox-error", text: this.error }));
    } else if (this.messages.length === 0 && !this.loading) {
      nodes.push(h("p", { class: "inbox__empty", "data-testid": "inbox-empty", text: "No new messages." }));
    } else {
      for (const message of this.messages) {
        nodes.push(
          h(
            "article",
            { class: "inbox__item", "data-testid": "inbox-item", "data-id": String(message.id) },
            h(
              "header",
              { class: "inbox__meta" },
              h("span", { class: "inbox__from", text: sender(message) }),
              h("span", { class: "inbox__kind", text: message.kind || "message" }),
              h("time", { class: "inbox__time", text: when(message.created_at) }),
            ),
            markdownElement({ class: "inbox__body markdown" }, message.body),
            ...(message.kind === "tell" && message.from && message.from !== "user" ? [this.replyForm(message)] : []),
          ),
        );
      }
    }
    this.listEl.replaceChildren(...nodes);
  }
}
