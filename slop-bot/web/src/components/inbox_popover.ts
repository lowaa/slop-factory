import { wireImageInput } from "../attachments";
import { h } from "../dom";
import { markdownElement } from "../markdown";
import type { InboxMessage } from "../types";
import "./inbox_popover.scss";

export function inboxPeer(message: InboxMessage): string {
  if (message.from === "user") {
    if (message.kind === "system" || message.kind === "nudge" || message.to === "user") return "slop-bot";
    return message.to || "slop-bot";
  }
  return message.from || "slop-bot";
}

interface Conversation {
  peer: string;
  ticket: string;
  answerable: boolean;
  messages: InboxMessage[];
  latest: InboxMessage;
}

function conversationsOf(messages: InboxMessage[]): Conversation[] {
  const byPeer = new Map<string, InboxMessage[]>();
  for (const message of messages) {
    const peer = inboxPeer(message);
    const list = byPeer.get(peer) ?? [];
    list.push(message);
    byPeer.set(peer, list);
  }
  const out: Conversation[] = [];
  for (const [peer, list] of byPeer) {
    const sorted = [...list].sort((a, b) => a.id - b.id);
    const ticket = list.find((m) => m.ticket)?.ticket ?? "";
    const answerable = list.some((m) => m.answerable !== false);
    out.push({ peer, ticket, answerable, messages: sorted, latest: sorted[sorted.length - 1] });
  }
  return out.sort((a, b) => b.latest.id - a.latest.id);
}

function sender(message: InboxMessage): string {
  if (message.from === "user") return "You";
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

function preview(message: InboxMessage): string {
  const text = message.body.replace(/[#*_`>\-]+/g, " ").replace(/\s+/g, " ").trim();
  if (!text) return "(empty)";
  return text.length > 140 ? `${text.slice(0, 140)}…` : text;
}

export class InboxPopover {
  readonly el: HTMLElement;
  private readonly listEl: HTMLElement;
  private readonly closeBtn: HTMLButtonElement;
  private readonly onClose: () => void;
  private readonly onReply: (peer: string, text: string, ticket: string) => Promise<string | void>;
  private readonly onConversationOpened: (peer: string) => void;
  private readonly onOpenTicket: (ticket: string) => void;
  private showEnded = false;
  private messages: InboxMessage[] = [];
  private unreadIds = new Set<number>();
  private active: string | null = null;
  private openFlag = false;
  private loading = false;
  private error: string | null = null;
  private notice = "";
  private signature = "";
  private readonly drafts = new Map<string, string>();

  constructor(options: {
    onClose: () => void;
    onReply: (peer: string, text: string, ticket: string) => Promise<string | void>;
    onConversationOpened: (peer: string) => void;
    onOpenTicket: (ticket: string) => void;
  }) {
    this.onClose = options.onClose;
    this.onReply = options.onReply;
    this.onConversationOpened = options.onConversationOpened;
    this.onOpenTicket = options.onOpenTicket;
    this.closeBtn = h(
      "button",
      { type: "button", class: "inbox__close", "data-testid": "inbox-close", "aria-label": "Close inbox", onclick: () => this.close() },
      "×",
    );
    this.listEl = h("div", { class: "inbox__list", "data-testid": "inbox-list" });
    const filter = h("label", { class: "inbox__filter" },
      h("input", {
        type: "checkbox",
        "data-testid": "inbox-show-ended",
        onchange: (event: Event) => {
          this.showEnded = (event.target as HTMLInputElement).checked;
          if (!this.showEnded && this.active) {
            const active = conversationsOf(this.messages).find((c) => c.peer === this.active);
            if (active && !active.answerable) this.active = null;
          }
          this.render();
        },
      }),
      "Show unanswerable",
    );
    this.el = h(
      "aside",
      { class: "inbox", "data-testid": "inbox", hidden: true, "aria-label": "Inbox" },
      h("header", { class: "inbox__head" }, h("strong", { text: "Inbox" }), this.closeBtn),
      filter,
      this.listEl,
    );
  }

  isOpen(): boolean {
    return this.openFlag;
  }

  activePeer(): string | null {
    return this.active;
  }

  open(): void {
    this.openFlag = true;
    this.el.hidden = false;
    this.render();
  }

  close(): void {
    if (!this.openFlag) return;
    this.openFlag = false;
    this.active = null;
    this.el.hidden = true;
    this.loading = false;
    this.error = null;
    this.onClose();
  }

  show(messages: InboxMessage[], unread: InboxMessage[]): void {
    const signature = `${messages.map((m) => `${m.id}:${m.status}`).join("|")}|u:${unread.map((m) => m.id).join(",")}`;
    if (signature === this.signature && !this.loading && !this.error) return;
    this.signature = signature;
    this.messages = messages;
    this.unreadIds = new Set(unread.map((m) => m.id));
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

  private openConversation(peer: string): void {
    this.active = peer;
    this.notice = "";
    this.onConversationOpened(peer);
    this.render();
    const history = this.listEl.querySelector<HTMLElement>(".inbox__messages");
    if (history) history.scrollTop = history.scrollHeight;
    const input = this.listEl.querySelector<HTMLInputElement>(".inbox__reply-input");
    input?.focus();
  }

  private backToList(): void {
    this.active = null;
    this.notice = "";
    this.render();
  }

  private render(): void {
    if (this.loading && this.messages.length === 0) {
      this.listEl.replaceChildren(h("p", { class: "inbox__empty", "data-testid": "inbox-loading", text: "Loading…" }));
      return;
    }
    if (this.error && this.messages.length === 0) {
      this.listEl.replaceChildren(h("p", { class: "inbox__error", "data-testid": "inbox-error", text: this.error }));
      return;
    }
    const conversations = conversationsOf(this.messages);
    const visible = this.showEnded ? conversations : conversations.filter((c) => c.answerable);
    if (this.active) {
      const conversation = conversations.find((c) => c.peer === this.active);
      if (!conversation || !visible.includes(conversation)) {
        this.active = null;
        this.render();
        return;
      }
      this.renderConversation(conversation);
      return;
    }
    if (visible.length === 0) {
      this.listEl.replaceChildren(
        h("p", { class: "inbox__empty", "data-testid": "inbox-empty", text: this.messages.length ? "No open sessions." : "No messages yet." }),
      );
      return;
    }
    this.listEl.replaceChildren(...visible.map((conversation) => this.renderConversationRow(conversation)));
  }

  private renderConversationRow(conversation: Conversation): HTMLElement {
    const unread = conversation.messages.filter((m) => this.unreadIds.has(m.id)).length;
    const button = h(
      "button",
      {
        type: "button",
        class: `inbox__conversation${unread > 0 ? " inbox__conversation--unread" : ""}`,
        "data-testid": "inbox-conversation",
        "data-peer": conversation.peer,
        onclick: () => this.openConversation(conversation.peer),
      },
      h(
        "header",
        { class: "inbox__meta" },
        h("span", { class: "inbox__from", text: conversation.peer }),
        !conversation.answerable ? h("span", { class: "inbox__ended", "data-testid": "inbox-ended", text: "ended" }) : null,
        unread > 0 ? h("span", { class: "inbox__unread", "data-testid": "inbox-unread", text: String(unread) }) : null,
        h("time", { class: "inbox__time", text: when(conversation.latest.created_at) }),
      ),
      h("p", { class: "inbox__preview", text: preview(conversation.latest) }),
    );
    return button;
  }

  private renderConversation(conversation: Conversation): void {
    const back = h(
      "button",
      { type: "button", class: "btn btn--small", "data-testid": "inbox-back", onclick: () => this.backToList() },
      "← Inbox",
    );
    const head = h(
      "div",
      { class: "inbox__conv-head" },
      back,
      h("strong", { class: "inbox__peer", text: conversation.peer }),
    );
    const messages = h(
      "div",
      { class: "inbox__messages" },
      ...conversation.messages.map((message) =>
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
      ),
    );
    const children: HTMLElement[] = [head, messages];
    if (!conversation.answerable) {
      const ended = h(
        "div",
        { class: "inbox__ended-note", "data-testid": "inbox-ended-note" },
        h("span", { text: conversation.peer === "slop-bot" ? "This is a notice — no reply." : "This session has ended." }),
      );
      if (conversation.ticket) {
        ended.append(
          h(
            "button",
            {
              type: "button",
              class: "btn btn--small",
              "data-testid": "inbox-open-ticket",
              onclick: () => this.onOpenTicket(conversation.ticket),
            },
            `Open ticket #${conversation.ticket}`,
          ),
        );
      }
      children.push(ended);
    } else if (conversation.peer !== "slop-bot") {
      children.push(this.composer(conversation));
    }
    this.listEl.replaceChildren(...children);
  }

  private composer(conversation: Conversation): HTMLElement {
    const peer = conversation.peer;
    const input = h("input", {
      type: "text",
      class: "inbox__reply-input",
      "data-testid": "inbox-reply-input",
      placeholder: `Message ${peer}…`,
      value: this.drafts.get(peer) ?? "",
    });
    const error = h("span", { class: "inbox__reply-error" });
    const note = h("span", {
      class: "inbox__reply-note",
      "data-testid": "inbox-reply-note",
      text: this.notice,
    });
    const button = h(
      "button",
      { type: "submit", class: "btn btn--small", "data-testid": "inbox-reply-send" },
      "Send",
    );
    const form = h("form", { class: "inbox__reply inbox__reply--bottom", "data-testid": "inbox-reply" }, input, button, error, note);
    input.addEventListener("input", () => this.drafts.set(peer, input.value));
    wireImageInput(
      input,
      (markdown) => {
        const pos = input.selectionStart ?? input.value.length;
        input.value = `${input.value.slice(0, pos)}${pos && !input.value.endsWith(" ") ? " " : ""}${markdown}${input.value.slice(pos)}`;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      },
      (message) => {
        error.textContent = message;
      },
    );
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      const text = input.value.trim();
      if (!text) return;
      button.disabled = true;
      error.textContent = "";
      note.textContent = "";
      this.notice = "";
      void this.onReply(peer, text, conversation.ticket)
        .then((notice) => {
          this.drafts.delete(peer);
          input.value = "";
          button.disabled = false;
          this.notice = typeof notice === "string" ? notice : "";
          if (this.notice) this.render();
          else note.textContent = "";
        })
        .catch((err: unknown) => {
          error.textContent = err instanceof Error ? err.message : "Couldn't send";
          button.disabled = false;
        });
    });
    return form;
  }
}
