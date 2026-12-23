import { h } from "../dom";
import { hasToken } from "../api";
import { LANDING_PATH } from "../pages";
import type { Ticket } from "../types";
import "./header.scss";

export type ViewMode = "board" | "graph";

export interface HeaderHandlers {
  onRefresh: () => void;
  onNewTicket: () => void;
  onOpenSettings: () => void;
  onInbox: () => void;
  onAgents: () => void;
  onActivity: () => void;
  onViewChange: (view: ViewMode) => void;
}

export interface HeaderView {
  update(tickets: Ticket[]): void;
  setRefreshing(refreshing: boolean): void;
  setUnread(count: number): void;
  setAgents(count: number): void;
  setView(view: ViewMode): void;
  // Shows the way back to the landing page, when there is a choice there.
  setOtherPages(shown: boolean): void;
}

export function createHeader(handlers: HeaderHandlers): { el: HTMLElement; view: HeaderView } {
  const summary = h("div", { class: "app-header__summary", "data-testid": "summary" });
  const agentsBadge = h("span", {
    class: "app-header__badge",
    "data-testid": "agents-count",
    hidden: true,
  });
  const agentsBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "agents-button",
      title: "Live agents",
      onclick: handlers.onAgents,
    },
    "Agents",
    agentsBadge,
  );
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
  const viewInput = (value: ViewMode, testId: string) =>
    h("input", {
      type: "radio",
      name: "view-mode",
      value,
      "data-testid": testId,
      onchange: () => handlers.onViewChange(value),
    });
  const boardInput = viewInput("board", "view-board");
  const graphInput = viewInput("graph", "view-graph");
  boardInput.checked = true;
  const viewToggle = h(
    "div",
    { class: "view-toggle", role: "radiogroup", "aria-label": "View" },
    h("label", { class: "view-toggle__option" }, boardInput, h("span", { text: "Board" })),
    h("label", { class: "view-toggle__option" }, graphInput, h("span", { text: "Graph" })),
  );
  const activityBtn = h(
    "button",
    {
      type: "button",
      class: "btn",
      "data-testid": "activity-button",
      title: "Recent ticket activity",
      onclick: handlers.onActivity,
    },
    "Activity",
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

  const pagesLink = h("a", {
    class: "app-header__pages",
    href: LANDING_PATH,
    "data-testid": "all-pages",
    hidden: true,
    text: "All pages",
  });

  const el = h(
    "header",
    { class: "app-header" },
    h(
      "div",
      { class: "app-header__brand" },
      h("span", { class: "app-header__title", text: "slop-bot kanban" }),
      pagesLink,
    ),
    summary,
    h(
      "div",
      { class: "app-header__actions" },
      agentsBtn,
      inboxBtn,
      activityBtn,
      viewToggle,
      refreshBtn,
      tokenBtn,
      newBtn,
    ),
  );

  const view: HeaderView = {
    update(tickets) {
      const total = tickets.length;
      const inProgress = tickets.filter(
        (t) =>
          t.workflow?.stage === "dev_working" ||
          t.workflow?.stage === "lead_working" ||
          t.status === "in_progress",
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
    setAgents(count) {
      agentsBadge.textContent = count > 0 ? String(count) : "";
      agentsBadge.hidden = count <= 0;
    },
    setView(mode) {
      boardInput.checked = mode === "board";
      graphInput.checked = mode === "graph";
    },
    setOtherPages(shown) {
      pagesLink.hidden = !shown;
      // Says the answer is in, for tests that check the link stays hidden.
      el.dataset.otherPages = String(shown);
    },
  };

  return { el, view };
}
