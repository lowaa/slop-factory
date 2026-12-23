import { wireImageInput } from "../attachments";
import { h } from "../dom";
import { humanize, isBlocked } from "../columns";
import { formatDateTime, principalLabel, repoLabel, timeAgo } from "../format";
import { githubIssueLink, prLabelFromUrl, prLink } from "../links";
import { markdownElement } from "../markdown";
import { TranscriptPanel } from "./transcript_panel";
import type { Comment, Ticket } from "../types";
import "./ticket_drawer.scss";

export interface DrawerHandlers {
  onClose: () => void;
  onEdit: (ticket: Ticket) => void;
  onDelete: (ticket: Ticket) => void;
  onAddComment: (id: string, body: string) => Promise<void>;
  onDecision: (id: string, action: "approve" | "request-changes", comment: string) => Promise<void>;
  onOpenTicket: (id: string) => void;
  findTicket: (id: string) => Ticket | undefined;
}

// The ticket detail drawer. The skeleton (toolbar, comment form) is built
// once and stays put across poll refreshes; only the detail region is
// replaced, so the comment textarea never loses focus or half-typed text.
export class TicketDrawer {
  readonly el: HTMLElement;
  private readonly handlers: DrawerHandlers;
  private readonly titleEl: HTMLElement;
  private readonly idEl: HTMLElement;
  private readonly badgesEl: HTMLElement;
  private readonly detailEl: HTMLElement;
  private readonly editBtn: HTMLButtonElement;
  private readonly deleteBtn: HTMLButtonElement;
  private readonly commentInput: HTMLTextAreaElement;
  private readonly commentSubmit: HTMLButtonElement;
  private readonly commentError: HTMLElement;
  private readonly commentForm: HTMLElement;
  private ticketId: string | null = null;
  private ticket: Ticket | null = null;
  private lastSignature = "";
  private submitting = false;
  private deciding = false;
  private activeTab: "comments" | "session" = "comments";
  private transcriptPanel: TranscriptPanel | null = null;
  private transcriptTicket: string | null = null;

  constructor(handlers: DrawerHandlers) {
    this.handlers = handlers;

    this.idEl = h("span", { class: "drawer__id", "data-testid": "drawer-id" });
    this.titleEl = h("h2", { class: "drawer__title", "data-testid": "drawer-title" });
    this.badgesEl = h("div", { class: "drawer__badges" });

    this.editBtn = h(
      "button",
      {
        type: "button",
        class: "btn btn--small",
        "data-testid": "ticket-edit",
        onclick: () => this.ticket && this.handlers.onEdit(this.ticket),
      },
      "Edit",
    );
    this.deleteBtn = h(
      "button",
      {
        type: "button",
        class: "btn btn--small btn--danger",
        "data-testid": "ticket-delete",
        onclick: () => this.ticket && this.handlers.onDelete(this.ticket),
      },
      "Delete",
    );

    this.detailEl = h("div", { class: "drawer__detail", "data-testid": "drawer-detail" });

    this.commentInput = h("textarea", {
      class: "textarea",
      id: "comment-input",
      "data-testid": "comment-input",
      rows: "3",
      placeholder: "Add a comment…",
      "aria-label": "Add a comment",
      oninput: () => this.syncCommentForm(),
    });
    this.commentError = h("p", { class: "drawer__error", "data-testid": "comment-error", role: "alert", hidden: true });
    this.commentSubmit = h(
      "button",
      { type: "submit", class: "btn btn--primary", "data-testid": "comment-submit", disabled: true },
      "Add comment",
    );
    this.commentForm = h(
      "form",
      {
        class: "comment-form",
        "data-testid": "comment-form",
        onsubmit: (event: Event) => {
          event.preventDefault();
          void this.submitComment();
        },
      },
      h("label", { class: "sr-only", for: "comment-input", text: "Add a comment" }),
      this.commentInput,
      this.commentError,
      h("div", { class: "comment-form__actions" }, this.commentSubmit),
    );

    this.el = h(
      "aside",
      {
        class: "drawer",
        "data-testid": "ticket-drawer",
        "aria-label": "Ticket details",
        hidden: true,
      },
      h(
        "header",
        { class: "drawer__header" },
        h(
          "div",
          { class: "drawer__heading" },
          h("div", { class: "drawer__eyebrow" }, this.idEl, this.badgesEl),
          this.titleEl,
        ),
        h(
          "button",
          {
            type: "button",
            class: "drawer__close",
            "data-testid": "drawer-close",
            "aria-label": "Close ticket details",
            title: "Close",
            onclick: () => this.handlers.onClose(),
          },
          "×",
        ),
      ),
      h(
        "div",
        { class: "drawer__body" },
        h("div", { class: "drawer__toolbar" }, this.editBtn, this.deleteBtn),
        this.detailEl,
        this.commentForm,
      ),
    );

    this.commentInput.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
        event.preventDefault();
        void this.submitComment();
      }
    });
    wireImageInput(
      this.commentInput,
      (markdown) => {
        const start = this.commentInput.selectionStart ?? this.commentInput.value.length;
        const end = this.commentInput.selectionEnd ?? start;
        const before = this.commentInput.value.slice(0, start);
        const after = this.commentInput.value.slice(end);
        const separator = before && !before.endsWith("\n") ? "\n" : "";
        this.commentInput.value = `${before}${separator}${markdown}${after}`;
        this.commentInput.dispatchEvent(new Event("input", { bubbles: true }));
      },
      (message) => {
        this.commentError.textContent = message;
        this.commentError.hidden = false;
      },
    );
  }

  isOpen(): boolean {
    return !this.el.hidden;
  }

  currentId(): string | null {
    return this.ticketId;
  }

  currentTicket(): Ticket | null {
    return this.ticket;
  }

  // Opens the drawer on a ticket, clearing any state from a previous one.
  show(ticketId: string): void {
    const switching = this.ticketId !== ticketId;
    this.ticketId = ticketId;
    this.el.hidden = false;
    if (switching) {
      this.ticket = null;
      this.lastSignature = "";
      this.activeTab = "comments";
      this.destroyTranscript();
      this.commentForm.hidden = false;
      this.commentInput.value = "";
      this.commentError.hidden = true;
      this.commentError.textContent = "";
      this.titleEl.textContent = `Ticket #${ticketId}`;
      this.idEl.textContent = `#${ticketId}`;
      this.badgesEl.replaceChildren();
      this.detailEl.replaceChildren(h("p", { class: "drawer__placeholder", "data-testid": "drawer-loading", text: "Loading…" }));
      this.editBtn.disabled = true;
      this.deleteBtn.disabled = true;
      this.syncCommentForm();
    }
  }

  close(): void {
    this.ticketId = null;
    this.ticket = null;
    this.lastSignature = "";
    this.activeTab = "comments";
    this.destroyTranscript();
    this.commentForm.hidden = false;
    this.el.hidden = true;
    this.detailEl.replaceChildren();
  }

  // Renders the selected ticket's detail, or a load error. Called on every
  // poll refresh; re-renders only when the ticket actually changed.
  update(detail: Ticket | null, loadError: string | null): void {
    if (!this.isOpen()) return;
    if (detail) {
      this.ticket = detail;
      this.editBtn.disabled = false;
      this.deleteBtn.disabled = false;
    }
    const signature = JSON.stringify({ detail, loadError });
    if (signature === this.lastSignature) return;
    this.lastSignature = signature;

    if (!detail) {
      this.detailEl.replaceChildren(
        h("p", {
          class: `drawer__placeholder${loadError ? " drawer__placeholder--error" : ""}`,
          text: loadError ? `Couldn't load ticket: ${loadError}` : "Loading…",
        }),
      );
      return;
    }

    this.renderHeader(detail);
    const body = this.el.querySelector<HTMLElement>(".drawer__body");
    const scrollTop = body?.scrollTop ?? 0;
    this.detailEl.replaceChildren(...this.renderDetail(detail));
    this.commentForm.hidden = this.activeTab === "session";
    if (body) body.scrollTop = scrollTop;
  }

  private renderHeader(ticket: Ticket): void {
    this.idEl.textContent = `#${ticket.id}`;
    this.titleEl.textContent = ticket.title;
    const badges: HTMLElement[] = [];
    const add = (text: string, variant: string, testId?: string) =>
      badges.push(h("span", { class: `badge badge--${variant}`, "data-testid": testId, text }));
    if (isBlocked(ticket)) add("Blocked", "blocked", "drawer-blocked");
    if (ticket.urgent) add("Urgent", "urgent");
    const role = ticket.workflow?.role;
    if (role) add(humanize(role), "role");
    const kind = ticket.workflow?.kind;
    if (kind === "epic" || kind === "deploy") add(humanize(kind), "kind");
    if (ticket.background) add("Background", "muted");
    if (ticket.auto_merge) add("Auto-merge", "muted");
    this.badgesEl.replaceChildren(...badges);
  }

  private renderDetail(ticket: Ticket): HTMLElement[] {
    const issue = githubIssueLink(ticket);
    const pr = prLink(ticket);
    const epicId = ticket.workflow?.epic_id;
    const sections: HTMLElement[] = [];

    const meta = h("dl", { class: "meta", "data-testid": "drawer-meta" });
    const item = (label: string, ...value: (Node | string | null)[]) => {
      const nodes = value.filter((v): v is Node | string => v !== null);
      if (!nodes.length) return;
      meta.append(h("div", { class: "meta__item" }, h("dt", { class: "meta__label", text: label }), h("dd", { class: "meta__value" }, ...nodes)));
    };
    const linkButton = (id: string, label: string) =>
      h(
        "button",
        {
          type: "button",
          class: "link-button",
          onclick: () => this.handlers.onOpenTicket(id),
        },
        label,
      );
    const ticketRef = (id: string) => {
      const ref = this.handlers.findTicket(id);
      return ref ? `#${id} · ${ref.title}` : `#${id}`;
    };

    const wf = ticket.workflow;
    const derivedState = (() => {
      if (ticket.status === "done") return "Done";
      if (ticket.status === "cancelled") return "Cancelled";
      if (isBlocked(ticket)) return "Blocked";
      if (wf?.stage) return humanize(wf.stage);
      return humanize(ticket.status);
    })();
    item("Status", h("span", { "data-testid": "drawer-status", text: derivedState }));
    if (wf && (wf.kind || wf.role)) {
      const parts = [wf.kind, wf.role].filter(Boolean).map((v) => humanize(String(v)));
      item("Workflow", h("span", { "data-testid": "drawer-workflow", text: parts.join(" · ") }));
    }
    if (epicId) {
      item("Epic", linkButton(epicId, ticketRef(epicId)));
    }
    if (ticket.parent && ticket.parent !== epicId) {
      item("Parent", linkButton(ticket.parent, ticketRef(ticket.parent)));
    }
    if (ticket.assignee) item("Assignee", h("span", { "data-testid": "drawer-assignee", text: ticket.assignee }));
    if (ticket.repos?.length) {
      item(
        "Repos",
        h(
          "span",
          { class: "meta__chips" },
          ...ticket.repos.map((repo) => h("span", { class: "chip", title: repo, text: repoLabel(repo) })),
        ),
      );
    }
    if (pr) {
      item(
        "Pull request",
        h("a", { href: pr.href, target: "_blank", rel: "noopener noreferrer", "data-testid": "drawer-pr-link", text: pr.label }),
      );
    }
    if (issue) {
      item(
        "GitHub issue",
        h("a", { href: issue.href, target: "_blank", rel: "noopener noreferrer", "data-testid": "drawer-issue-link", text: issue.label }),
      );
    }
    if (ticket.auto_merge) item("Auto-merge", "On");
    if (ticket.urgent) {
      item(
        "Urgent",
        h("span", { class: "meta__urgent", "data-testid": "drawer-urgent", text: ticket.urgent_reason || "Yes" }),
      );
    }
    if (ticket.background) item("Background", "Yes");
    if (ticket.blocked_by?.length) {
      item(
        "Blocked by",
        h(
          "ul",
          { class: "meta__list", "data-testid": "drawer-blocked-by" },
          ...ticket.blocked_by.map((ref) => {
            const id = ref.id ?? "";
            const label = id ? ticketRef(id) : `${ref.title ?? "blocker"}${ref.status ? ` (${ref.status})` : ""}`;
            return h("li", {}, id ? linkButton(id, label) : label);
          }),
        ),
      );
    }
    if (ticket.agent && (ticket.agent.harness || ticket.agent.model)) {
      const spec = [ticket.agent.harness, ticket.agent.model, ticket.agent.effort].filter(Boolean).join(" · ");
      item("Agent spec", h("span", { text: spec }));
    }
    if (ticket.created_by) item("Created by", h("span", { text: principalLabel(ticket.created_by) }));
    if (ticket.created_at) item("Created", h("span", { title: formatDateTime(ticket.created_at), text: timeAgo(ticket.created_at) }));
    if (ticket.updated_at) item("Updated", h("span", { title: formatDateTime(ticket.updated_at), text: timeAgo(ticket.updated_at) }));

    sections.push(h("section", { class: "drawer__section" }, meta));

    const stage = ticket.workflow?.stage;
    if (stage === "in_review" || stage === "reviewing") {
      if (ticket.workflow?.kind !== "epic") {
        sections.push(
          h(
            "section",
            { class: "drawer__section", "data-testid": "review-waiting" },
            h("h3", { class: "drawer__section-title", text: "Agent review" }),
            h("p", {
              class: "drawer__muted",
              text:
                stage === "reviewing"
                  ? "A reviewer agent is reviewing this ticket. No human approval is needed."
                  : "Waiting for a reviewer agent. No human approval is needed.",
            }),
          ),
        );
      } else {
        const decide = (action: "approve" | "request-changes") => () => void this.submitDecision(action);
        sections.push(
          h(
            "section",
            { class: "drawer__section", "data-testid": "review-decision" },
            h("h3", { class: "drawer__section-title", text: "Human review" }),
            h("p", { class: "drawer__muted", text: "Approve or request changes. Any text in the comment box below is sent with the decision." }),
            h(
              "div",
              { class: "drawer__actions" },
              h(
                "button",
                { type: "button", class: "btn btn--primary", "data-testid": "review-approve", disabled: this.deciding, onclick: decide("approve") },
                "Approve",
              ),
              h(
                "button",
                { type: "button", class: "btn", "data-testid": "review-request-changes", disabled: this.deciding, onclick: decide("request-changes") },
                "Request Changes",
              ),
            ),
          ),
        );
      }
    }

    if (ticket.reviews?.length) {
      const reviews = h(
        "ul",
        { class: "meta__list", "data-testid": "drawer-reviews" },
        ...ticket.reviews.map((review) =>
          h(
            "li",
            {},
            review.url
              ? h("a", {
                  href: review.url,
                  target: "_blank",
                  rel: "noopener noreferrer",
                  text: prLabelFromUrl(review.url, review.number),
                })
              : prLabelFromUrl("", review.number),
            review.state ? ` · ${review.state}` : "",
            review.branch ? ` · ${review.branch}` : "",
            review.checked_at ? ` · ${timeAgo(review.checked_at)}` : "",
          ),
        ),
      );
      sections.push(h("section", { class: "drawer__section" }, h("h3", { class: "drawer__section-title", text: "Reviews" }), reviews));
    }

    if (ticket.harnesses?.length) {
      const runs = h(
        "ul",
        { class: "meta__list", "data-testid": "drawer-harnesses" },
        ...ticket.harnesses.map((run) => {
          const spec = [run.spec?.harness, run.spec?.model, run.spec?.effort].filter(Boolean).join(" · ");
          const bits = [run.agent, run.state, spec, run.started ? `started ${timeAgo(run.started)}` : ""].filter(Boolean);
          return h("li", {}, bits.join(" · "));
        }),
      );
      sections.push(h("section", { class: "drawer__section" }, h("h3", { class: "drawer__section-title", text: "Harnesses" }), runs));
    }

    sections.push(
      h(
        "section",
        { class: "drawer__section" },
        h("h3", { class: "drawer__section-title", text: "Description" }),
        ticket.body
          ? markdownElement({ class: "drawer__text markdown", "data-testid": "drawer-body" }, ticket.body)
          : h("p", { class: "drawer__muted", "data-testid": "drawer-body", text: "No description." }),
      ),
    );

    sections.push(this.renderActivity(ticket));
    return sections;
  }

  private renderActivity(ticket: Ticket): HTMLElement {
    const comments = ticket.comments ?? [];
    const tab = (id: "comments" | "session", label: string) =>
      h(
        "button",
        {
          type: "button",
          role: "tab",
          class: `tab${this.activeTab === id ? " tab--active" : ""}`,
          "aria-selected": this.activeTab === id ? "true" : "false",
          "data-testid": `tab-${id}`,
          onclick: () => this.setTab(id),
        },
        label,
      );
    const content =
      this.activeTab === "comments"
        ? h(
            "div",
            { class: "comments", "data-testid": "comment-list", role: "tabpanel" },
            ...(comments.length
              ? comments.map((comment) => renderComment(comment))
              : [h("p", { class: "drawer__muted", "data-testid": "comment-empty", text: "No comments yet." })]),
          )
        : this.renderSession(ticket);
    return h(
      "section",
      { class: "drawer__section drawer__activity" },
      h("div", { class: "tabs", role: "tablist", "data-testid": "drawer-tabs" }, tab("comments", `Comments (${comments.length})`), tab("session", "Session")),
      content,
    );
  }

  private setTab(tab: "comments" | "session"): void {
    if (this.activeTab === tab) return;
    this.activeTab = tab;
    if (tab === "comments") this.transcriptPanel?.pause();
    this.lastSignature = "";
    this.update(this.ticket, null);
  }

  private renderSession(ticket: Ticket): HTMLElement {
    if (!this.ticketId) return h("p", { class: "drawer__muted", text: "No ticket selected." });
    const sessions = (ticket.harnesses ?? [])
      .filter((run) => Boolean(run.agent))
      .map((run) => ({
        agent: run.agent as string,
        role: run.role,
        state: run.state,
        started: run.started,
        ended: run.ended,
      }));
    if (!this.transcriptPanel || this.transcriptTicket !== this.ticketId) {
      this.transcriptPanel?.destroy();
      this.transcriptPanel = new TranscriptPanel(sessions, () => this.el.querySelector<HTMLElement>(".drawer__body"));
      this.transcriptTicket = this.ticketId;
    } else {
      this.transcriptPanel.setSessions(sessions);
    }
    this.transcriptPanel.resume();
    return this.transcriptPanel.el;
  }

  private destroyTranscript(): void {
    this.transcriptPanel?.destroy();
    this.transcriptPanel = null;
    this.transcriptTicket = null;
  }

  private syncCommentForm(): void {
    const empty = this.commentInput.value.trim() === "";
    this.commentSubmit.disabled = this.submitting || empty;
    this.commentSubmit.textContent = this.submitting ? "Adding…" : "Add comment";
    this.commentInput.disabled = this.submitting;
  }

  private async submitDecision(action: "approve" | "request-changes"): Promise<void> {
    const id = this.ticketId;
    if (!id || this.deciding) return;
    const comment = this.commentInput.value.trim();
    this.deciding = true;
    this.commentError.hidden = true;
    this.commentError.textContent = "";
    this.lastSignature = "";
    this.update(this.ticket, null);
    try {
      await this.handlers.onDecision(id, action, comment);
      this.commentInput.value = "";
      this.syncCommentForm();
    } catch (error) {
      this.commentError.textContent = error instanceof Error ? error.message : "Couldn't record the decision";
      this.commentError.hidden = false;
    } finally {
      this.deciding = false;
      this.lastSignature = "";
      this.update(this.ticket, null);
    }
  }

  private async submitComment(): Promise<void> {
    const id = this.ticketId;
    if (!id || this.submitting) return;
    const body = this.commentInput.value.trim();
    if (!body) return;
    this.submitting = true;
    this.commentError.hidden = true;
    this.commentError.textContent = "";
    this.syncCommentForm();
    try {
      await this.handlers.onAddComment(id, body);
      this.commentInput.value = "";
    } catch (error) {
      this.commentError.textContent = error instanceof Error ? error.message : "Couldn't add comment";
      this.commentError.hidden = false;
    } finally {
      this.submitting = false;
      this.syncCommentForm();
    }
  }
}

function renderComment(comment: Comment): HTMLElement {
  return h(
    "article",
    { class: "comment", "data-testid": "comment" },
    h(
      "header",
      { class: "comment__head" },
      h("strong", { class: "comment__author", text: principalLabel(comment.author) || "unknown" }),
      h("time", {
        class: "comment__time",
        title: formatDateTime(comment.created_at),
        text: timeAgo(comment.created_at),
      }),
    ),
    markdownElement({ class: "comment__body markdown", "data-testid": "comment-body" }, comment.body),
  );
}