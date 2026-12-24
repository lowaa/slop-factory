import { h } from "../dom";
import { signatureOf } from "../signature";
import { columnOf, columnsFor, type ColumnDef } from "../columns";
import { renderTicketCard, type CardHandlers } from "./ticket_card";
import type { Ticket } from "../api";
import "./graph.scss";

interface GraphOptions {
  handlers: CardHandlers;
}

interface GraphEdge {
  from: string;
  to: string;
  kind: "blocker" | "epic";
}

const CARD_W = 238;
const GAP_X = 68;
const GAP_Y = 26;
const LEFT = 20;
const TOP = 46;
const SLOT_H = 176;
const SVG_NS = "http://www.w3.org/2000/svg";


function isEpic(ticket: Ticket): boolean {
  return ticket.workflow?.kind === "epic";
}

function epicOf(ticket: Ticket): string {
  return ticket.workflow?.epicId || ticket.parent || "";
}

// The dependency graph view. Cards are positioned left-to-right by lifecycle
// stage; blocker edges are solid arrows (dependency -> dependent) and epic
// links are dashed lines from child to its epic, when epics are shown.
export class Graph {
  readonly el: HTMLElement;
  private readonly handlers: CardHandlers;
  private readonly viewport: HTMLElement;
  private readonly canvas: HTMLElement;
  private readonly showEpicsInput: HTMLInputElement;
  private readonly stageEls: HTMLElement[] = [];
  private showEpics = true;
  private lastTickets: readonly Ticket[] = [];
  private lastSelected: string | null = null;
  private workflowOn = false;
  private columns: readonly ColumnDef[] = [];
  private edges: GraphEdge[] = [];
  private width = 0;
  private height = 0;
  private signature = "";
  private resizeObserver: ResizeObserver | null = null;

  constructor(options: GraphOptions) {
    this.handlers = options.handlers;
    this.showEpicsInput = h("input", {
      type: "checkbox",
      "data-testid": "graph-show-epics",
      onchange: () => {
        this.showEpics = this.showEpicsInput.checked;
        this.signature = "";
        this.update(this.lastTickets, this.lastSelected, this.workflowOn);
      },
    });
    this.showEpicsInput.checked = true;
    const toolbar = h(
      "div",
      { class: "graph__toolbar" },
      h("label", { class: "checkbox graph__toggle" }, this.showEpicsInput, "Show epics"),
      h("span", { class: "graph__hint", text: "Dependencies run left → right · open → done" }),
    );
    this.canvas = h("div", { class: "graph__canvas", "data-testid": "graph-canvas" });
    this.viewport = h(
      "div",
      { class: "graph__viewport", "data-testid": "graph-viewport" },
      this.canvas,
    );
    this.el = h(
      "section",
      { class: "graph", "data-testid": "graph", "aria-label": "Ticket dependency graph", hidden: true },
      toolbar,
      this.viewport,
    );
    if (typeof ResizeObserver !== "undefined") {
      this.resizeObserver = new ResizeObserver(() => this.drawEdges());
      this.resizeObserver.observe(this.canvas);
    }
    window.addEventListener("resize", this.onWindowResize);
  }

  private readonly onWindowResize = () => this.drawEdges();

  update(tickets: readonly Ticket[], selectedId: string | null, workflowOn: boolean): void {
    this.workflowOn = workflowOn;
    this.columns = columnsFor(workflowOn);
    this.lastTickets = tickets;
    this.lastSelected = selectedId;
    const signature = signatureOf({ tickets, selectedId, workflowOn, showEpics: this.showEpics });
    if (signature === this.signature) return;
    this.signature = signature;
    this.render(tickets, selectedId);
  }

  private stageColumn(ticket: Ticket): number {
    return Math.max(0, this.columns.indexOf(columnOf(ticket, this.workflowOn)));
  }

  private render(tickets: readonly Ticket[], selectedId: string | null): void {
    const visible = this.showEpics ? tickets : tickets.filter((ticket) => !isEpic(ticket));
    const byId = new Map(visible.map((ticket) => [ticket.id, ticket]));
    const edges: GraphEdge[] = [];
    for (const ticket of visible) {
      for (const blocker of ticket.blockedBy) {
        const from = blocker.id;
        if (from && from !== ticket.id && byId.has(from)) {
          edges.push({ from, to: ticket.id, kind: "blocker" });
        }
      }
      if (this.showEpics) {
        const epic = epicOf(ticket);
        if (epic && epic !== ticket.id && byId.has(epic)) {
          edges.push({ from: ticket.id, to: epic, kind: "epic" });
        }
      }
    }
    this.edges = edges;

    this.canvas.replaceChildren();
    this.stageEls.length = 0;
    for (let i = 0; i < this.columns.length; i++) {
      const stage = h("div", {
        class: "graph__stage",
        "data-testid": `graph-stage-${this.columns[i].id}`,
        text: this.columns[i].title,
      });
      stage.style.left = `${LEFT + i * (CARD_W + GAP_X)}px`;
      stage.style.width = `${CARD_W}px`;
      this.stageEls.push(stage);
      this.canvas.append(stage);
    }

    const svg = document.createElementNS(SVG_NS, "svg");
    svg.setAttribute("class", "graph__edges");
    svg.setAttribute("data-testid", "graph-edges");
    const defs = document.createElementNS(SVG_NS, "defs");
    for (const [id, cls] of [
      ["graph-arrow", "graph__arrow"],
      ["graph-arrow-epic", "graph__arrow graph__arrow--epic"],
    ]) {
      const marker = document.createElementNS(SVG_NS, "marker");
      marker.setAttribute("id", id);
      marker.setAttribute("viewBox", "0 0 10 10");
      marker.setAttribute("refX", "8");
      marker.setAttribute("refY", "5");
      marker.setAttribute("markerWidth", "6");
      marker.setAttribute("markerHeight", "6");
      marker.setAttribute("orient", "auto-start-reverse");
      const path = document.createElementNS(SVG_NS, "path");
      path.setAttribute("d", "M 0 0 L 10 5 L 0 10 z");
      path.setAttribute("class", cls);
      marker.append(path);
      defs.append(marker);
    }
    svg.append(defs);
    this.canvas.append(svg);

    // Pack cards into rows per stage column; a card starts near its blocker
    // predecessors' rows where it can, so chains read horizontally.
    const byColumn = new Map<number, Ticket[]>();
    for (const ticket of visible) {
      const column = this.stageColumn(ticket);
      const list = byColumn.get(column) ?? [];
      list.push(ticket);
      byColumn.set(column, list);
    }
    const rowOf = new Map<string, number>();
    const occupied = new Map<number, Set<number>>();
    const predecessors = new Map<string, string[]>();
    for (const edge of edges) {
      if (edge.kind !== "blocker") continue;
      const list = predecessors.get(edge.to) ?? [];
      list.push(edge.from);
      predecessors.set(edge.to, list);
    }
    const columnKeys = [...byColumn.keys()].toSorted((a, b) => a - b);
    for (const column of columnKeys) {
      const list = byColumn.get(column) ?? [];
      list.sort((a, b) => Number(a.id) - Number(b.id) || a.id.localeCompare(b.id));
      const used = occupied.get(column) ?? new Set<number>();
      occupied.set(column, used);
      for (const ticket of list) {
        const predRows = (predecessors.get(ticket.id) ?? [])
          .map((id) => rowOf.get(id))
          .filter((row): row is number => row !== undefined);
        let desired = 0;
        if (predRows.length > 0) {
          desired = Math.round(predRows.reduce((sum, row) => sum + row, 0) / predRows.length);
        }
        let row = desired;
        while (used.has(row)) row++;
        used.add(row);
        rowOf.set(ticket.id, row);
      }
    }

    let maxColumn = 0;
    let maxRow = 0;
    const nodeById = new Map<string, HTMLElement>();
    for (const ticket of visible) {
      const column = this.stageColumn(ticket);
      const row = rowOf.get(ticket.id) ?? 0;
      maxColumn = Math.max(maxColumn, column);
      maxRow = Math.max(maxRow, row);
      const node = h(
        "div",
        {
          class: `graph__node${isEpic(ticket) ? " graph__node--epic" : ""}`,
          "data-testid": "graph-node",
          "data-ticket-id": ticket.id,
        },
        renderTicketCard(ticket, ticket.id === selectedId, this.handlers),
      );
      node.style.left = `${LEFT + column * (CARD_W + GAP_X)}px`;
      node.style.top = `${TOP + row * (SLOT_H + GAP_Y)}px`;
      node.style.width = `${CARD_W}px`;
      nodeById.set(ticket.id, node);
      this.canvas.append(node);
    }
    this.width = LEFT + (maxColumn + 1) * (CARD_W + GAP_X) - GAP_X + LEFT;
    this.height = TOP + (maxRow + 1) * (SLOT_H + GAP_Y) + 20;
    this.canvas.style.width = `${this.width}px`;
    this.canvas.style.height = `${this.height}px`;
    svg.setAttribute("width", String(this.width));
    svg.setAttribute("height", String(this.height));
    svg.setAttribute("viewBox", `0 0 ${this.width} ${this.height}`);
    this.drawEdges();
    requestAnimationFrame(() => this.drawEdges());
  }

  private drawEdges(): void {
    if (this.el.hidden) return;
    const svg = this.canvas.querySelector<SVGSVGElement>(".graph__edges");
    if (!svg) return;
    for (const old of svg.querySelectorAll(".graph__edge")) old.remove();
    const nodeById = new Map<string, HTMLElement>();
    for (const node of this.canvas.querySelectorAll<HTMLElement>('[data-testid="graph-node"]')) {
      const id = node.dataset.ticketId ?? "";
      if (id) nodeById.set(id, node);
    }
    for (const edge of this.edges) {
      const fromEl = nodeById.get(edge.from);
      const toEl = nodeById.get(edge.to);
      if (!fromEl || !toEl) continue;
      const from = {
        left: fromEl.offsetLeft,
        right: fromEl.offsetLeft + fromEl.offsetWidth,
        middle: fromEl.offsetLeft + fromEl.offsetWidth / 2,
        top: fromEl.offsetTop,
        bottom: fromEl.offsetTop + fromEl.offsetHeight,
        centerY: fromEl.offsetTop + fromEl.offsetHeight / 2,
      };
      const to = {
        left: toEl.offsetLeft,
        right: toEl.offsetLeft + toEl.offsetWidth,
        middle: toEl.offsetLeft + toEl.offsetWidth / 2,
        top: toEl.offsetTop,
        bottom: toEl.offsetTop + toEl.offsetHeight,
        centerY: toEl.offsetTop + toEl.offsetHeight / 2,
      };
      let x1: number;
      let y1: number;
      let x2: number;
      let y2: number;
      if (edge.kind === "epic") {
        // Child -> epic: connect the nearest horizontal sides, or vertical
        // sides when they share a column.
        if (to.middle >= from.middle) {
          x1 = from.right;
          y1 = from.centerY;
          x2 = to.left;
          y2 = to.centerY;
        } else {
          x1 = from.left;
          y1 = from.centerY;
          x2 = to.right;
          y2 = to.centerY;
        }
      } else if (to.middle >= from.middle) {
        x1 = from.right;
        y1 = from.centerY;
        x2 = to.left;
        y2 = to.centerY;
      } else {
        x1 = from.left;
        y1 = from.centerY;
        x2 = to.right;
        y2 = to.centerY;
      }
      const dx = Math.max(32, Math.abs(x2 - x1) / 2);
      const dir = x2 >= x1 ? 1 : -1;
      const path = document.createElementNS(SVG_NS, "path");
      path.setAttribute(
        "d",
        `M ${x1} ${y1} C ${x1 + dx * dir} ${y1}, ${x2 - dx * dir} ${y2}, ${x2} ${y2}`,
      );
      path.setAttribute("class", `graph__edge graph__edge--${edge.kind}`);
      path.setAttribute("data-testid", "graph-edge");
      path.setAttribute("data-kind", edge.kind);
      path.setAttribute("data-from", edge.from);
      path.setAttribute("data-to", edge.to);
      path.setAttribute("marker-end", `url(#${edge.kind === "epic" ? "graph-arrow-epic" : "graph-arrow"})`);
      svg.append(path);
    }
  }
}
