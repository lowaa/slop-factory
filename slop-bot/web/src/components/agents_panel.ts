import { h } from "../dom";
import { humanize } from "../columns";
import { timeAgo } from "../format";
import type { AgentStatus } from "../types";
import { SessionTranscript } from "./transcript_panel";
import "./agents_panel.scss";

function stateLabel(agent: AgentStatus): string {
  return agent.parked_at ? `${humanize(agent.state)} (parked)` : humanize(agent.state);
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
  private activeId: string | null = null;
  private activeMeta: AgentStatus | null = null;
  private activeEnded = false;
  private transcript: SessionTranscript | null = null;
  private signature = "";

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
    this.onClose();
  }

  show(agents: AgentStatus[]): void {
    if (!this.openFlag) return;
    this.agents = agents;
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
    this.render();
  }

  private select(agent: AgentStatus): void {
    this.activeId = agent.id;
    this.activeMeta = agent;
    this.activeEnded = false;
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
    this.destroyTranscript();
    this.render();
  }

  private destroyTranscript(): void {
    this.transcript?.destroy();
    this.transcript = null;
  }

  private render(): void {
    const signature = JSON.stringify({
      loading: this.loading,
      error: this.error,
      agents: this.agents,
      activeId: this.activeId,
      activeMeta: this.activeMeta,
      activeEnded: this.activeEnded,
    });
    if (signature === this.signature) return;
    this.signature = signature;

    if (this.activeId && this.activeMeta) {
      this.renderDetail();
      return;
    }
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
            h("span", { class: `agents__state agents__state--${agent.state}`, "data-testid": "agent-row-state", text: stateLabel(agent) }),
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

  private renderDetail(): void {
    const agent = this.activeMeta;
    if (!agent) return;
    const meta = [agent.pool, agent.harness, agent.model, agent.effort].filter(Boolean).join(" · ");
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
    const ticketBtn = agent.ticket
      ? h(
          "button",
          {
            type: "button",
            class: "btn btn--small",
            "data-testid": "agent-open-ticket",
            onclick: () => {
              const ticket = agent.ticket;
              this.close();
              this.onOpenTicket(ticket);
            },
          },
          `Open ticket #${agent.ticket}`,
        )
      : null;
    const header = h(
      "div",
      { class: "agents__detail-head" },
      h(
        "div",
        { class: "agents__detail-title" },
        h("span", { class: `agents__state agents__state--${agent.state}`, "data-testid": "agent-detail-state", text: stateLabel(agent) }),
        h("strong", { class: "agents__id", "data-testid": "agent-detail-id", text: agent.id }),
        this.activeEnded ? h("span", { class: "agents__ended", "data-testid": "agent-ended", text: "ended" }) : null,
      ),
      h("div", { class: "agents__detail-actions" }, backBtn, ticketBtn),
    );
    const summary = h(
      "div",
      { class: "agents__detail-meta" },
      agent.ticket
        ? h("div", { "data-testid": "agent-detail-ticket" }, `Ticket #${agent.ticket}${agent.title ? ` · ${agent.title}` : ""}`)
        : null,
      meta ? h("div", { text: meta }) : null,
      agent.note ? h("div", { class: "agents__note", "data-testid": "agent-detail-note", text: agent.note }) : null,
      h("div", {
        class: "agents__activity",
        text: [
          agent.since ? `in state ${timeAgo(agent.since)}` : "",
          agent.last_event_at ? `last event ${timeAgo(agent.last_event_at)}` : "",
          agent.last_tool ? `last tool ${agent.last_tool}` : "",
        ]
          .filter(Boolean)
          .join(" · "),
      }),
    );
    const scroll = h("div", { class: "agents__scroll", "data-testid": "agent-transcript" });
    if (this.transcript) scroll.append(this.transcript.el);
    this.bodyEl.replaceChildren(header, summary, scroll);
    this.transcript?.resume();
  }
}
