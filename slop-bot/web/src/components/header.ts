import { h } from "../dom";
import { hasToken } from "../api";
import type { Ticket } from "../types";
import "./header.scss";

export interface HeaderHandlers {
  onRefresh: () => void;
  onNewTicket: () => void;
  onOpenSettings: () => void;
  onInbox: () => void;
}

export interface HeaderView {
  update(tickets: Ticket[]): void;
  setRefreshing(refreshing: boolean): void;
  setUnread(count: number): void;
}

export function createHeader(handlers: HeaderHandlers): { el: HTMLElement; view: HeaderView } {
  const summary = h("div", { class: "app-header__summary", "data-testid": "summary" });
  const inboxBadge = h("span", {
    class: "app-header__badge",
    "data-testid": "inbox-count",
    hidden: true,
  });
  const inboxBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "inbox-button",
      title: "Inbox",
      onclick: handlers.onInbox,
    },
    "Inbox",
    inboxBadge,
  );
  const refreshBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "refresh",
      title: "Refresh now",
      onclick: handlers.onRefresh,
    },
    "Refresh",
  );
  const tokenBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "settings",
      title: "API token settings",
      onclick: handlers.onOpenSettings,
    },
    "Token",
  );
  const newBtn = h(
    "button",
    {
      type: "button",
      class: "btn btn--primary",
      "data-testid": "new-ticket",
      onclick: handlers.onNewTicket,
    },
    "New ticket",
  );

  const el = h(
    "header",
    { class: "app-header" },
    h(
      "div",
      { class: "app-header__brand" },
      h("span", { class: "app-header__title", text: "slop-bot kanban" }),
    ),
    summary,
    h("div", { class: "app-header__actions" }, inboxBtn, refreshBtn, tokenBtn, newBtn),
  );

  const view: HeaderView = {
    update(tickets) {
      const total = tickets.length;
      const inProgress = tickets.filter(
        (t) => t.workflow?.stage === "dev_working" || t.status === "in_progress",
      ).length;
      const urgent = tickets.filter((t) => t.urgent).length;
      const parts = [`${total} ticket${total === 1 ? "" : "s"}`, `${inProgress} in progress`];
      if (urgent) parts.push(`${urgent} urgent`);
      summary.textContent = parts.join(" · ");
      tokenBtn.classList.toggle("app-header__token--set", hasToken());
    },
    setRefreshing(refreshing) {
      refreshBtn.disabled = refreshing;
      refreshBtn.textContent = refreshing ? "Refreshing…" : "Refresh";
    },
    setUnread(count) {
      inboxBadge.textContent = count > 0 ? String(count) : "";
      inboxBadge.hidden = count <= 0;
    },
  };

  return { el, view };
}