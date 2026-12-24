import { h } from "../dom";
import { signatureOf } from "../signature";
import { COLUMNS, columnsFor, groupByColumn } from "../columns";
import { renderTicketCard, type CardHandlers } from "./ticket_card";
import type { Ticket } from "../api";
import "./board.scss";

export interface BoardOptions {
  handlers: CardHandlers;
}

// The board builds its columns once and, on each refresh, only replaces the
// card list of columns whose tickets actually changed. That keeps scroll
// positions and avoids flicker while polling.
export class Board {
  readonly el: HTMLElement;
  private readonly columns = new Map<
    string,
    { section: HTMLElement; count: HTMLElement; cards: HTMLElement; signature: string }
  >();
  private readonly handlers: CardHandlers;

  constructor(options: BoardOptions) {
    this.handlers = options.handlers;
    this.el = h("div", { class: "board", "data-testid": "board" });
    for (const column of COLUMNS) {
      const count = h("span", { class: "column__count", "data-testid": `column-count-${column.id}`, text: "0" });
      const cards = h("div", { class: "column__cards" });
      const section = h(
        "section",
        {
          class: "column",
          "data-testid": `column-${column.id}`,
          "data-column-id": column.id,
          "aria-label": column.title,
        },
        h(
          "header",
          { class: "column__header" },
          h("h2", { class: "column__title", text: column.title }),
          count,
        ),
        cards,
      );
      this.columns.set(column.id, { section, count, cards, signature: "" });
      this.el.append(section);
    }
  }

  update(tickets: readonly Ticket[], selectedId: string | null, workflowOn: boolean): void {
    const groups = groupByColumn(tickets, workflowOn);
    const shown = columnsFor(workflowOn);
    const epicTitle = (id: string) => tickets.find((t) => t.id === id)?.title ?? "";
    for (const column of COLUMNS) {
      const state = this.columns.get(column.id);
      if (!state) continue;
      state.section.hidden = !shown.includes(column);
      const list = groups.get(column.id) ?? [];
      state.count.textContent = String(list.length);

      const signature = signatureOf({
        // Only the column holding the selected ticket cares about selection.
        selected: list.some((t) => t.id === selectedId),
        cards: list.map((t) => ({
          t,
          epic: epicTitle(t.workflow?.epicId || t.parent || ""),
        })),
      });
      if (signature === state.signature) continue;
      state.signature = signature;

      if (list.length === 0) {
        state.cards.replaceChildren(h("p", { class: "column__empty", text: "No tickets" }));
        continue;
      }
      state.cards.replaceChildren(
        ...list.map((ticket) => renderTicketCard(ticket, ticket.id === selectedId, this.handlers)),
      );
    }
  }
}
