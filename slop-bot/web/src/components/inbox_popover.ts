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

  constructor(options: { onClose: () => void }) {
    this.onClose = options.onClose;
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
    this.messages = [];
    this.loading = false;
    this.error = null;
    this.onClose();
  }

  show(messages: InboxMessage[]): void {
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
          ),
        );
      }
    }
    this.listEl.replaceChildren(...nodes);
  }
}
