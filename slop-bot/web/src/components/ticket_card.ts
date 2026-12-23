import { h } from "../dom";
import { isBlocked, humanize } from "../columns";
import { principalLabel, repoLabel } from "../format";
import { githubIssueBadge, prLink } from "../links";
import type { Ticket } from "../types";
import "./ticket_card.scss";

export interface CardHandlers {
  onOpen: (id: string) => void;
  findTicket: (id: string) => Ticket | undefined;
}

function badge(text: string, variant: string, extra: Record<string, string> = {}) {
  return h("span", { class: `badge badge--${variant}`, ...extra, text });
}

// A board card. The whole card opens the ticket, except links inside it.
export function renderTicketCard(ticket: Ticket, selected: boolean, handlers: CardHandlers): HTMLElement {
  const pr = prLink(ticket);
  const issue = githubIssueBadge(ticket);
  const epicId = ticket.workflow?.epic_id || ticket.parent;
  const epic = epicId ? handlers.findTicket(epicId) : undefined;
  const blocked = isBlocked(ticket);
  const commentCount = ticket.comments?.length ?? 0;
  const assignee = ticket.assignee || (ticket.created_by?.kind === "user" ? "" : principalLabel(ticket.created_by));

  const open = () => handlers.onOpen(ticket.id);

  const card = h(
    "article",
    {
      class: `ticket-card${selected ? " ticket-card--selected" : ""}${ticket.urgent ? " ticket-card--urgent" : ""}`,
      "data-testid": "ticket-card",
      "data-ticket-id": ticket.id,
      tabindex: "0",
      role: "button",
      "aria-label": `Open ticket ${ticket.id}: ${ticket.title}`,
      onclick: (event: MouseEvent) => {
        if (event.target instanceof Element && event.target.closest("a, button")) return;
        open();
      },
      onkeydown: (event: KeyboardEvent) => {
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault();
          open();
        }
      },
    },
    h(
      "div",
      { class: "ticket-card__top" },
      h("span", { class: "ticket-card__id", "data-testid": "card-id", text: `#${ticket.id}` }),
      h("h3", { class: "ticket-card__title", "data-testid": "ticket-title", text: ticket.title }),
    ),
    (() => {
      const badges: HTMLElement[] = [];
      if (blocked) {
        badges.push(badge(`Blocked${ticket.blocked_by?.length ? ` (${ticket.blocked_by.length})` : ""}`, "blocked", { "data-testid": "blocked-badge" }));
      }
      if (ticket.urgent) badges.push(badge(ticket.urgent_reason ? `Urgent: ${ticket.urgent_reason}` : "Urgent", "urgent", { "data-testid": "urgent-badge" }));
      if (epicId) badges.push(badge(`Epic #${epicId}${epic ? `: ${epic.title}` : ""}`, "epic", { "data-testid": "epic-badge", title: epic ? epic.title : `Epic #${epicId}` }));
      const role = ticket.workflow?.role;
      if (role) badges.push(badge(humanize(role), "role", { "data-testid": "role-badge" }));
      const kind = ticket.workflow?.kind;
      if (kind === "epic" || kind === "deploy") badges.push(badge(humanize(kind), "kind", { "data-testid": "kind-badge" }));
      if (issue) badges.push(badge(issue, "issue", { "data-testid": "issue-badge" }));
      if (ticket.background) badges.push(badge("Background", "muted"));
      if (ticket.auto_merge) badges.push(badge("Auto-merge", "muted"));
      if (!badges.length) return null;
      return h("div", { class: "ticket-card__badges" }, ...badges);
    })(),
    h(
      "div",
      { class: "ticket-card__meta" },
      assignee ? h("span", { class: "ticket-card__meta-item", "data-testid": "card-assignee", title: `Assignee: ${assignee}` }, assignee) : null,
      ...(ticket.repos ?? []).slice(0, 3).map((repo) =>
        h("span", { class: "chip", title: repo, text: repoLabel(repo) }),
      ),
      (ticket.repos?.length ?? 0) > 3
        ? h("span", { class: "chip chip--more", text: `+${(ticket.repos?.length ?? 0) - 3}` })
        : null,
      pr
        ? h(
            "a",
            {
              class: "ticket-card__pr",
              href: pr.href,
              target: "_blank",
              rel: "noopener noreferrer",
              "data-testid": "card-pr-link",
              title: `Pull request ${pr.label}`,
            },
            pr.label,
          )
        : null,
      h(
        "span",
        { class: "ticket-card__comments", "data-testid": "card-comments", title: `${commentCount} comment${commentCount === 1 ? "" : "s"}` },
        `${commentCount} 💬`,
      ),
    ),
  );

  return card;
}
