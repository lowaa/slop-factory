import { h } from "../dom";
import { humanize } from "../columns";
import { timeAgo } from "../format";
import type { AgentStatus, Ticket } from "../types";
import { SessionTranscript } from "./transcript_panel";
import "./agents_panel.scss";

/**
 * Agent state is the internal FSM leaf. `waiting_merge` is also what
 * `slop-bot wait` parks on, so a lead waiting between child sweeps shows
 * waiting_merge while its epic is still lead_working: name the ticket's
 * workflow context rather than calling every parked lead "Waiting Merge".
 */
function stateLabel(agent: AgentStatus, stage?: string): string {
  if (agent.state === "waiting_merge") {
    if (stage === "in_review" || stage === "reviewing") return "Waiting for review";
    if (stage === "approved" || stage === "merging") return "Waiting to merge";
    return "Waiting";
  }
  return agent.parked_at ? `${humanize(agent.state)} (parked)` : humanize(agent.state);
}

interface DetailView {
  stateEl: HTMLElement;
  idEl: HTMLElement;
  endedEl: HTMLElement;
  ticketEl: HTMLElement;
  metaEl: HTMLElement;
  noteEl: HTMLElement;
  activityEl: HTMLElement;
  scrollEl: HTMLElement;
}

// The live-agents panel: who is awake, what state they are in, and a
// drill-down into any agent's transcript with the same auto-follow behaviour
// as the ticket drawer's session tab.
export class AgentsPanel {
  readonly el: HTMLElement;
  private readonly bodyEl: HTMLElement;
  private readonly onClose: () => void;
  private readonly onOpenTicket: (ticket: string) => void;
  private openFlag = false;
  private loading = false;
  private error: string | null = null;
  private agents: AgentStatus[] = [];
  private stages = new Map<string, string>();
  private activeId: string | null = null;
  private activeMeta: AgentStatus | null = null;
  private activeEnded = false;
  private transcript: SessionTranscript | null = null;
  private signature = "";
  private detailAgentId: string | null = null;
  private detail: DetailView | null = null;

  constructor(options: { onClose: () => void; onOpenTicket: (ticket: string) => void }) {
    this.onClose = options.onClose;
    this.onOpenTicket = options.onOpenTicket;
    this.bodyEl = h("div", { class: "agents__body", "data-testid": "agents-body" });
    const closeBtn = h(
      "button",
      {
        type: "button",
        class: "agents__close",
        "data-testid": "agents-close",
        "aria-label": "Close agents",
        onclick: () => this.close(),
      },
      "×",
    );
    this.el = h(
      "aside",
      { class: "agents", "data-testid": "agents", hidden: true, "aria-label": "Agents" },
      h("header", { class: "agents__head" }, h("strong", { text: "Agents" }), closeBtn),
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
    this.activeId = null;
    this.activeMeta = null;
    this.activeEnded = false;
    this.destroyTranscript();
    this.el.hidden = true;
    this.loading = false;
    this.error = null;
    this.signature = "";
    this.onClose();
  }

  show(agents: AgentStatus[], tickets: Ticket[] = []): void {
    if (!this.openFlag) return;
    this.agents = agents;
    const stages = new Map<string, string>();
    for (const ticket of tickets) {
      const stage = ticket.workflow?.stage || ticket.status;
      if (stage) stages.set(ticket.id, stage);
    }
    this.stages = stages;
    this.loading = false;
    this.error = null;
    if (this.activeId) {
      const found = agents.find((agent) => agent.id === this.activeId) ?? null;
      if (found) {
        this.activeMeta = found;
        this.activeEnded = false;
      } else {
        this.activeEnded = true;
      }
      this.transcript?.setEnded(this.activeEnded);
    }
    this.render();
  }

  setError(error: string): void {
    if (!this.openFlag) return;
    this.loading = false;
    this.error = error;
    this.signature = "";
    this.render();
  }

  private select(agent: AgentStatus): void {
    this.activeId = agent.id;
    this.activeMeta = agent;
    this.activeEnded = false;
    this.signature = "";
    this.detail = null;
    this.detailAgentId = null;
    this.destroyTranscript();
    this.transcript = new SessionTranscript(
      agent.id,
      () => this.el.querySelector<HTMLElement>(".agents__scroll"),
      false,
    );
    this.render();
    this.transcript.resume();
  }

  private back(): void {
    this.activeId = null;
    this.activeMeta = null;
    this.activeEnded = false;
    this.signature = "";
    this.detail = null;
    this.detailAgentId = null;
    this.destroyTranscript();
    this.render();
  }

  private destroyTranscript(): void {
    this.transcript?.destroy();
    this.transcript = null;
  }

  private render(): void {
    if (this.activeId && this.activeMeta) {
      this.renderDetail(this.activeMeta);
      return;
    }
    const signature = JSON.stringify({
      loading: this.loading,
      error: this.error,
      agents: this.agents,
      stages: Object.fromEntries(this.stages),
    });
    if (signature === this.signature) return;
    this.signature = signature;

    if (this.loading) {
      this.bodyEl.replaceChildren(h("p", { class: "agents__empty", "data-testid": "agents-loading", text: "Loading…" }));
      return;
    }
    if (this.error) {
      this.bodyEl.replaceChildren(h("p", { class: "agents__error", "data-testid": "agents-error", text: this.error }));
      return;
    }
    if (this.agents.length === 0) {
      this.bodyEl.replaceChildren(h("p", { class: "agents__empty", "data-testid": "agents-empty", text: "No live agents." }));
      return;
    }
    this.bodyEl.replaceChildren(
      ...this.agents.map((agent) => {
        const meta = [agent.pool, agent.harness, agent.model, agent.effort].filter(Boolean).join(" · ");
        const activity = [
          agent.last_event_at ? `last ${timeAgo(agent.last_event_at)}` : "",
          agent.last_tool ? `tool ${agent.last_tool}` : "",
          agent.since ? `in state ${timeAgo(agent.since)}` : "",
        ].filter(Boolean);
        const stage = this.stages.get(agent.ticket);
        return h(
          "button",
          {
            type: "button",
            class: "agents__row",
            "data-testid": "agent-row",
            "data-agent": agent.id,
            onclick: () => this.select(agent),
          },
          h(
            "div",
            { class: "agents__row-head" },
            h("span", { class: `agents__state agents__state--${agent.state}`, "data-testid": "agent-row-state", text: stateLabel(agent, stage) }),
            h("span", { class: "agents__id", text: agent.id }),
          ),
          h(
            "div",
            { class: "agents__ticket", "data-testid": "agent-row-ticket" },
            agent.ticket ? `#${agent.ticket}${agent.title ? ` · ${agent.title}` : ""}` : agent.title || "(no ticket)",
          ),
          meta ? h("div", { class: "agents__meta", text: meta }) : null,
          agent.note ? h("div", { class: "agents__note", "data-testid": "agent-row-note", text: agent.note }) : null,
          activity.length ? h("div", { class: "agents__activity", text: activity.join(" · ") }) : null,
        );
      }),
    );
  }

  // The detail DOM is built once per agent and its text nodes updated in
  // place: replacing the scroll container on every status poll would reset
  // its scrollTop and break transcript auto-follow.
  private renderDetail(agent: AgentStatus): void {
    if (this.detailAgentId !== agent.id || !this.detail) {
      this.buildDetail(agent);
      this.detailAgentId = agent.id;
    }
    this.updateDetail(agent);
    this.transcript?.resume();
  }

  private buildDetail(agent: AgentStatus): void {
    const stateEl = h("span", { class: "agents__state", "data-testid": "agent-detail-state" });
    const idEl = h("strong", { class: "agents__id", "data-testid": "agent-detail-id" });
    const endedEl = h("span", { class: "agents__ended", "data-testid": "agent-ended", text: "ended", hidden: true });
    const backBtn = h(
      "button",
      {
        type: "button",
        class: "btn btn--small",
        "data-testid": "agent-back",
        onclick: () => this.back(),
      },
      "← Agents",
    );
    const ticket = agent.ticket;
    const ticketBtn = ticket
      ? h(
          "button",
          {
            type: "button",
            class: "btn btn--small",
            "data-testid": "agent-open-ticket",
            onclick: () => {
              this.close();
              this.onOpenTicket(ticket);
            },
          },
          `Open ticket #${ticket}`,
        )
      : null;
    const header = h(
      "div",
      { class: "agents__detail-head" },
      h("div", { class: "agents__detail-title" }, stateEl, idEl, endedEl),
      h("div", { class: "agents__detail-actions" }, backBtn, ticketBtn),
    );
    const ticketEl = h("div", { "data-testid": "agent-detail-ticket" });
    const metaEl = h("div");
    const noteEl = h("div", { class: "agents__note", "data-testid": "agent-detail-note" });
    const activityEl = h("div", { class: "agents__activity" });
    const summary = h("div", { class: "agents__detail-meta" }, ticketEl, metaEl, noteEl, activityEl);
    const scrollEl = h("div", { class: "agents__scroll", "data-testid": "agent-transcript" });
    if (this.transcript) scrollEl.append(this.transcript.el);
    this.bodyEl.replaceChildren(header, summary, scrollEl);
    this.detail = { stateEl, idEl, endedEl, ticketEl, metaEl, noteEl, activityEl, scrollEl };
  }

  private updateDetail(agent: AgentStatus): void {
    const view = this.detail;
    if (!view) return;
    view.stateEl.className = `agents__state agents__state--${agent.state}`;
    view.stateEl.textContent = stateLabel(agent, this.stages.get(agent.ticket));
    view.idEl.textContent = agent.id;
    view.endedEl.hidden = !this.activeEnded;

    const ticket = agent.ticket ? `Ticket #${agent.ticket}${agent.title ? ` · ${agent.title}` : ""}` : agent.title || "";
    view.ticketEl.textContent = ticket;
    view.ticketEl.hidden = !ticket;

    const meta = [agent.pool, agent.harness, agent.model, agent.effort].filter(Boolean).join(" · ");
    view.metaEl.textContent = meta;
    view.metaEl.hidden = !meta;

    view.noteEl.textContent = agent.note || "";
    view.noteEl.hidden = !agent.note;

    view.activityEl.textContent = [
      agent.since ? `in state ${timeAgo(agent.since)}` : "",
      agent.last_event_at ? `last event ${timeAgo(agent.last_event_at)}` : "",
      agent.last_tool ? `last tool ${agent.last_tool}` : "",
    ]
      .filter(Boolean)
      .join(" · ");
  }
}
