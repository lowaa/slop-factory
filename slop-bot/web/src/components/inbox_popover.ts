import { h } from "../dom";
import { markdownElement } from "../markdown";
import type { InboxMessage } from "../types";
import { ReplyComposer, type SendReply } from "./reply_composer";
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
    const sorted = list.toSorted((a, b) => a.id - b.id);
    const ticket = list.find((m) => m.ticket)?.ticket ?? "";
    const answerable = list.some((m) => m.answerable !== false);
    out.push({ peer, ticket, answerable, messages: sorted, latest: sorted[sorted.length - 1] });
  }
  return out.toSorted((a, b) => b.latest.id - a.latest.id);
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
  const text = message.body.replace(/[#*_`>-]+/g, " ").replace(/\s+/g, " ").trim();
  if (!text) return "(empty)";
  return text.length > 140 ? `${text.slice(0, 140)}…` : text;
}

interface ConversationView {
  peer: string;
  messages: HTMLElement;
  footerEl: HTMLElement;
  // What the footer shows now, so it is only replaced when that changes.
  footer: string | null;
}

export class InboxPopover {
  readonly el: HTMLElement;
  private readonly listEl: HTMLElement;
  private readonly closeBtn: HTMLButtonElement;
  private readonly onClose: () => void;
  private readonly onReply: SendReply;
  private readonly onConversationOpened: (peer: string) => void;
  private readonly onOpenTicket: (ticket: string) => void;
  private showEnded = false;
  private messages: InboxMessage[] = [];
  private unreadIds = new Set<number>();
  private active: string | null = null;
  private openFlag = false;
  private loading = false;
  private error: string | null = null;
  private signature = "";
  private view: ConversationView | null = null;
  private readonly composers = new Map<string, ReplyComposer>();

  constructor(options: {
    onClose: () => void;
    onReply: SendReply;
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
    const showEnded = h("input", {
      type: "checkbox",
      "data-testid": "inbox-show-ended",
      onchange: () => {
        this.showEnded = showEnded.checked;
        if (!this.showEnded && this.active) {
          const active = conversationsOf(this.messages).find((c) => c.peer === this.active);
          if (active && !active.answerable) this.active = null;
        }
        this.render();
      },
    });
    const filter = h("label", { class: "inbox__filter" }, showEnded, "Show unanswerable");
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
    this.composers.get(peer)?.clearNote();
    this.onConversationOpened(peer);
    this.render();
    if (!this.view) return;
    this.view.messages.scrollTop = this.view.messages.scrollHeight;
    if (this.view.footer === "reply") this.composers.get(peer)?.focus();
  }

  private backToList(): void {
    this.active = null;
    this.render();
  }

  private render(): void {
    if (this.messages.length === 0) this.view = null;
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
      const inUse = this.composers.get(this.active)?.isInUse();
      if (!conversation || !(inUse || visible.includes(conversation))) {
        this.active = null;
        this.render();
        return;
      }
      this.renderConversation(conversation);
      return;
    }
    this.view = null;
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

  // The view is built once per conversation and only its messages replaced, so
  // one arriving never takes the reply box's text or focus.
  private renderConversation(conversation: Conversation): void {
    const messages = conversation.messages.map((message) => renderMessage(message));
    const view = this.view?.peer === conversation.peer ? this.view : this.openView(conversation.peer);
    const { scrollTop, scrollHeight, clientHeight } = view.messages;
    const atBottom = scrollHeight - scrollTop - clientHeight <= 32;
    view.messages.replaceChildren(...messages);
    view.messages.scrollTop = atBottom ? view.messages.scrollHeight : scrollTop;
    const footer = this.footerFor(conversation);
    if (view.footer !== footer.kind) {
      view.footer = footer.kind;
      view.footerEl.replaceChildren(...footer.build());
    }
  }

  private openView(peer: string): ConversationView {
    const back = h(
      "button",
      { type: "button", class: "btn btn--small", "data-testid": "inbox-back", onclick: () => this.backToList() },
      "← Inbox",
    );
    const messages = h("div", { class: "inbox__messages", "data-testid": "inbox-messages" });
    const footerEl = h("div");
    const head = h("div", { class: "inbox__conv-head" }, back, h("strong", { class: "inbox__peer", text: peer }));
    this.listEl.replaceChildren(head, messages, footerEl);
    this.view = { peer, messages, footerEl, footer: null };
    return this.view;
  }

  private footerFor(conversation: Conversation): { kind: string; build: () => HTMLElement[] } {
    const { peer, ticket } = conversation;
    if (peer === "slop-bot" && conversation.answerable) return { kind: "none", build: () => [] };
    // A session that ends mid-reply keeps the box: the text can still go on
    // its ticket.
    if (conversation.answerable || this.composers.get(peer)?.isInUse()) {
      const composer = this.composer(peer);
      if (ticket) composer.ticket = ticket;
      return { kind: "reply", build: () => [composer.el] };
    }
    return { kind: `ended ${ticket}`, build: () => [this.endedNote(peer, ticket)] };
  }

  private composer(peer: string): ReplyComposer {
    let composer = this.composers.get(peer);
    if (!composer) {
      composer = new ReplyComposer(peer, this.onReply);
      this.composers.set(peer, composer);
    }
    return composer;
  }

  private endedNote(peer: string, ticket: string): HTMLElement {
    return h(
      "div",
      { class: "inbox__ended-note", "data-testid": "inbox-ended-note" },
      h("span", { text: peer === "slop-bot" ? "This is a notice — no reply." : "This session has ended." }),
      ticket
        ? h(
            "button",
            {
              type: "button",
              class: "btn btn--small",
              "data-testid": "inbox-open-ticket",
              onclick: () => this.onOpenTicket(ticket),
            },
            `Open ticket #${ticket}`,
          )
        : null,
    );
  }
}

function renderMessage(message: InboxMessage): HTMLElement {
  return h(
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
  );
}
