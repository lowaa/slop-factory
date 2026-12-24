import { h } from "../dom";
import { humanize } from "../columns";
import { agentStateLabel } from "../agent_state";
import { dateOf, formatDateTime, timeAgo } from "../format";
import { signatureOf } from "../signature";
import type { Event, Ticket } from "../api";
import "./activity_popover.scss";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function payloadOf(event: Event): Record<string, unknown> {
  try {
    const payload: unknown = JSON.parse(new TextDecoder().decode(event.payload));
    return isRecord(payload) ? payload : {};
  } catch {
    return {};
  }
}

const timeOf = (event: Event) => dateOf(event.at)?.getTime() ?? 0;

function stringField(payload: Record<string, unknown>, key: string): string {
  const value = payload[key];
  return typeof value === "string" ? value : "";
}

function eventLabel(type: string): string {
  const labels: Record<string, string> = {
    "ticket.created": "Ticket created",
    "ticket.updated": "Ticket updated",
    "ticket.assigned": "Ticket assigned",
    "ticket.commented": "Ticket commented",
    "ticket.blockers_changed": "Blockers changed",
    "ticket.unblocked": "Unblocked",
    "ticket.held": "Ticket held",
    "ticket.moved": "Ticket moved",
    "ticket.misconfigured": "Ticket misconfigured",
    "agent.spawned": "Agent started",
    "agent.resumed": "Agent resumed",
    "agent.state": "Agent state",
    "agent.parked": "Agent parked",
    "agent.park_refused": "Park refused",
    "agent.finished": "Agent finished",
    "agent.released": "Agent released",
    "agent.nudged": "Agent nudged",
    "agent.asked": "Agent asked",
    "agent.attached": "Agent attached",
    "agent.handed_back": "Agent handed back",
    "merge.authorised": "Merge authorised",
    "merge.refused": "Merge refused",
  };
  if (labels[type]) return labels[type];
  return humanize(type.replace(/^ticket\.|^agent\./, "")) || type;
}

function byLine(payload: Record<string, unknown>): string {
  if (!isRecord(payload.by)) return "";
  const kind = stringField(payload.by, "kind");
  const agent = stringField(payload.by, "agent");
  const ticket = stringField(payload.by, "ticket");
  if (kind === "user") return "by you";
  if (kind === "agent" && agent) return `by agent ${agent}${ticket ? ` (ticket #${ticket})` : ""}`;
  return kind ? `by ${kind}` : "";
}

function describeActivity(event: Event, stage?: string): string {
  const payload = payloadOf(event);
  const by = byLine(payload);
  switch (event.type) {
    case "agent.state": {
      const from = stringField(payload, "from");
      const to = stringField(payload, "to");
      const reason = stringField(payload, "reason");
      return [
        from && to
          ? `${agentStateLabel(from, stage)} → ${agentStateLabel(to, stage)}`
          : to
            ? agentStateLabel(to, stage)
            : "",
        reason,
      ]
        .filter(Boolean)
        .join(" · ");
    }
    case "agent.spawned": {
      const harness = stringField(payload, "harness");
      return harness ? `on ${harness}` : "";
    }
    case "agent.parked": {
      const state = stringField(payload, "state");
      return state ? `was ${humanize(state)}` : "";
    }
    case "agent.finished":
    case "agent.released":
      return stringField(payload, "reason");
    case "ticket.moved": {
      const from = stringField(payload, "from");
      const to = stringField(payload, "to");
      const why = stringField(payload, "why");
      return [from && to ? `${from} → ${to}` : "", why].filter(Boolean).join(" · ");
    }
    case "ticket.held": {
      const harness = stringField(payload, "harness");
      const until = stringField(payload, "until");
      return [harness ? `waiting on ${harness}` : "", until ? `until ${formatDateTime(until)}` : ""].filter(Boolean).join(" · ");
    }
    case "merge.refused": {
      const kind = stringField(payload, "kind");
      const detail = stringField(payload, "detail");
      return [kind, detail].filter(Boolean).join(": ");
    }
    default:
      if (event.type.startsWith("ticket.")) return by;
      if (event.type.startsWith("merge.")) return by;
      return "";
  }
}

export class ActivityPopover {
  readonly el: HTMLElement;
  private readonly bodyEl: HTMLElement;
  private readonly onClose: () => void;
  private readonly onOpenTicket: (ticket: string) => void;
  private openFlag = false;
  private loading = false;
  private error: string | null = null;
  private events: Event[] = [];
  private titles = new Map<string, string>();
  private stages = new Map<string, string>();
  private signature = "";

  constructor(options: { onClose: () => void; onOpenTicket: (ticket: string) => void }) {
    this.onClose = options.onClose;
    this.onOpenTicket = options.onOpenTicket;
    this.bodyEl = h("div", { class: "activity__body", "data-testid": "activity-list" });
    const closeBtn = h(
      "button",
      {
        type: "button",
        class: "activity__close",
        "data-testid": "activity-close",
        "aria-label": "Close activity",
        onclick: () => this.close(),
      },
      "×",
    );
    // jscpd:ignore-start -- the header popovers share their open/close shell
    this.el = h(
      "aside",
      { class: "activity", "data-testid": "activity", hidden: true, "aria-label": "Activity" },
      h("header", { class: "activity__head" }, h("strong", { text: "Activity" }), closeBtn),
      this.bodyEl,
    );
  }

  isOpen(): boolean {
    return this.openFlag;
  }

  open(): void {
    this.openFlag = true;
    this.el.hidden = false;
    this.loading = true;
    this.error = null;
    this.signature = "";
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

  // jscpd:ignore-end

  show(events: Event[], tickets: Ticket[] = []): void {
    if (!this.openFlag) return;
    this.events = events;
    this.titles = new Map(tickets.map((ticket) => [ticket.id, ticket.title]));
    this.stages = new Map(tickets.map((ticket) => [ticket.id, ticket.workflow?.stage || ticket.status]));
    this.loading = false;
    this.error = null;
    this.render();
  }

  setError(error: string): void {
    if (!this.openFlag) return;
    this.loading = false;
    this.error = error;
    this.render();
  }

  private render(): void {
    const sorted = this.events.toSorted((a, b) => timeOf(b) - timeOf(a) || Number(b.seq - a.seq));
    const signature = signatureOf({
      loading: this.loading,
      error: this.error,
      sorted,
      titles: Object.fromEntries(this.titles),
      stages: Object.fromEntries(this.stages),
    });
    if (signature === this.signature) return;
    this.signature = signature;

    if (this.loading && sorted.length === 0) {
      this.bodyEl.replaceChildren(h("p", { class: "activity__empty", "data-testid": "activity-loading", text: "Loading…" }));
      return;
    }
    if (this.error && sorted.length === 0) {
      this.bodyEl.replaceChildren(h("p", { class: "activity__error", "data-testid": "activity-error", text: this.error }));
      return;
    }
    if (sorted.length === 0) {
      this.bodyEl.replaceChildren(h("p", { class: "activity__empty", "data-testid": "activity-empty", text: "No activity yet." }));
      return;
    }
    this.bodyEl.replaceChildren(...sorted.map((event) => this.renderRow(event)));
  }

  private renderRow(event: Event): HTMLElement {
    const { ticket } = event;
    const title = ticket ? this.titles.get(ticket) ?? "" : "";
    const detail = describeActivity(event, ticket ? this.stages.get(ticket) : undefined);
    const meta = [event.agent ? `agent ${event.agent}` : "", detail].filter(Boolean).join(" · ");
    const row = h(
      "button",
      {
        type: "button",
        class: "activity__row",
        "data-testid": "activity-row",
        "data-seq": String(event.seq),
        "data-type": event.type,
        disabled: !ticket,
        onclick: () => {
          if (!ticket) return;
          this.close();
          this.onOpenTicket(ticket);
        },
      },
      h(
        "div",
        { class: "activity__row-head" },
        h("span", { class: "activity__type", "data-testid": "activity-type", text: eventLabel(event.type) }),
        h("time", { class: "activity__time", "data-testid": "activity-time", datetime: dateOf(event.at)?.toISOString(), title: formatDateTime(event.at), text: timeAgo(event.at) }),
      ),
      ticket ? h("div", { class: "activity__ticket", "data-testid": "activity-ticket", text: `#${ticket}${title ? ` · ${title}` : ""}` }) : null,
      meta ? h("div", { class: "activity__detail", "data-testid": "activity-detail", text: meta }) : null,
    );
    return row;
  }
}
