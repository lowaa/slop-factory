import { ApiError, api, getToken, setUnauthorizedHandler } from "./api";
import { ActivityPopover } from "./components/activity_popover";
import { AgentsPanel } from "./components/agents_panel";
import { Board } from "./components/board";
import { confirmDialog } from "./components/confirm_dialog";
import { Graph } from "./components/graph";
import { createHeader, type HeaderView, type ViewMode } from "./components/header";
import { hasOtherPages } from "./pages";
import { InboxPopover, inboxPeer } from "./components/inbox_popover";
import { TicketDrawer } from "./components/ticket_drawer";
import { openTicketForm } from "./components/ticket_form";
import { tokenDialog } from "./components/token_dialog";
import type { ModalHandle } from "./components/modal";
import { Refresher } from "./refresher";
import { h, clear } from "./dom";
import type {
  ActivityEvent,
  CreateTicketInput,
  InboxMessage,
  PatchTicketInput,
  Ticket,
} from "./types";

const POLL_MS = 3000;

interface Banner {
  kind: "refresh" | "action";
  text: string;
  link?: { href: string; text: string };
}

// The safe deletion settings' refusals: the user changes those settings on
// the management page's Settings, which the kanban (under /kanban/) links
// to.
const SAFE_DELETION_REFUSALS = new Set(["ticket_waited_on", "ticket_github_backed"]);

function settingsHref(): string {
  return new URL("../?view=settings", document.baseURI).toString();
}

interface AppState {
  tickets: Ticket[];
  loaded: boolean;
  listError: string | null;
  selectedId: string | null;
  detail: Ticket | null;
  detailError: string | null;
  banner: Banner | null;
  view: ViewMode;
  // Whether the team workflow is on, once the daemon has said.
  workflow: boolean | null;
}

function errorText(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error) return error.message;
  return "Something went wrong";
}

function isAuthError(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401;
}

export class App {
  private readonly state: AppState = {
    tickets: [],
    loaded: false,
    listError: null,
    selectedId: null,
    detail: null,
    detailError: null,
    banner: null,
    view: "board",
    workflow: null,
  };

  private readonly root: HTMLElement;
  private readonly headerView: HeaderView;
  private readonly board: Board;
  private readonly graph: Graph;
  private readonly drawer: TicketDrawer;
  private readonly inboxPopover: InboxPopover;
  private readonly activityPopover: ActivityPopover;
  private readonly agentsPanel: AgentsPanel;
  private readonly boardEl: HTMLElement;
  private readonly stateEl: HTMLElement;
  private readonly bannerEl: HTMLElement;
  private readonly bannerText: HTMLElement;
  private readonly bannerLink: HTMLAnchorElement;
  private readonly overlayEl: HTMLElement;

  private readonly list = new Refresher(() => this.refreshList());
  private readonly status = new Refresher(() => this.refreshStatus());
  private readonly inbox = new Refresher(() => this.refreshInbox());
  private readonly activity = new Refresher(() => this.refreshActivity());
  private detailSeq = 0;
  // The ticket a detail read is under way for.
  private detailLoading: string | null = null;
  private tokenPrompt: Promise<boolean> | null = null;
  // The user cancelled the token prompt: polling carries on, in case the
  // daemon starts to answer, but only something they do prompts again.
  private authDismissed = false;
  private pollTimer: number | null = null;
  private inboxMessages: InboxMessage[] = [];
  private inboxUnread: InboxMessage[] = [];
  private activityEvents: ActivityEvent[] = [];

  constructor(root: HTMLElement) {
    this.root = root;
    this.root.replaceChildren();

    const header = createHeader({
      onRefresh: () => this.userRefresh(),
      onNewTicket: () => this.openCreateDialog(),
      onOpenSettings: () => void this.openSettings(),
      onInbox: () => void this.openInbox(),
      onAgents: () => void this.openAgents(),
      onActivity: () => void this.openActivity(),
      onViewChange: (view) => this.setView(view),
    });
    this.headerView = header.view;

    this.bannerText = h("span", { class: "banner__text", "data-testid": "banner-text" });
    this.bannerLink = h("a", { class: "banner__link", "data-testid": "banner-link", hidden: true });
    this.bannerEl = h(
      "div",
      { class: "banner", "data-testid": "banner", role: "status", hidden: true },
      this.bannerText,
      this.bannerLink,
      h(
        "button",
        {
          type: "button",
          class: "btn btn--small banner__dismiss",
          "data-testid": "banner-dismiss",
          "aria-label": "Dismiss notice",
          onclick: () => this.setBanner(null),
        },
        "Dismiss",
      ),
    );

    this.stateEl = h("div", { class: "state-host" });
    this.board = new Board({
      handlers: {
        onOpen: (id) => this.openTicket(id),
        findTicket: (id) => this.findTicket(id),
      },
    });
    this.boardEl = this.board.el;
    this.graph = new Graph({
      handlers: {
        onOpen: (id) => this.openTicket(id),
        findTicket: (id) => this.findTicket(id),
      },
    });

    this.drawer = new TicketDrawer({
      onClose: () => this.closeTicket(),
      onEdit: (ticket) => this.openEditDialog(ticket),
      onDelete: (ticket) => void this.deleteTicket(ticket),
      onAddComment: (id, body) => this.addComment(id, body),
      onDecision: (id, action, comment, reviewed) => this.decideTicket(id, action, comment, reviewed),
      onOpenTicket: (id) => this.openTicket(id),
      findTicket: (id) => this.findTicket(id),
    });

    this.overlayEl = h("div", { id: "overlay-root" });
    this.inboxPopover = new InboxPopover({
      onClose: () => {},
      onConversationOpened: (peer) => void this.markPeerRead(peer),
      onOpenTicket: (ticket) => {
        this.inboxPopover.close();
        this.openTicket(ticket);
      },
      onReply: (peer, text, ticket) => this.reply(peer, text, ticket),
    });

    this.activityPopover = new ActivityPopover({
      onClose: () => {},
      onOpenTicket: (ticket) => this.openTicket(ticket),
    });

    this.agentsPanel = new AgentsPanel({
      onClose: () => {},
      onOpenTicket: (ticket) => this.openTicket(ticket),
    });

    const main = h("main", { class: "app-main" }, this.stateEl, this.boardEl, this.graph.el);
    const shell = h("div", { class: "app-shell" }, header.el, this.bannerEl, main);
    this.root.append(shell, this.drawer.el, this.inboxPopover.el, this.activityPopover.el, this.agentsPanel.el, this.overlayEl);

    setUnauthorizedHandler((background) => this.requireToken(background));

    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") this.tick();
    });
    document.addEventListener("keydown", (event) => {
      if (event.key !== "Escape" || document.querySelector("dialog[open]")) return;
      if (this.inboxPopover.isOpen()) {
        this.inboxPopover.close();
        return;
      }
      if (this.activityPopover.isOpen()) {
        this.activityPopover.close();
        return;
      }
      if (this.agentsPanel.isOpen()) {
        this.agentsPanel.close();
        return;
      }
      if (this.drawer.isOpen()) this.closeTicket();
    });
    document.addEventListener("pointerdown", (event) => {
      if (!this.inboxPopover.isOpen()) return;
      const target = event.target;
      if (!(target instanceof Element) || this.inboxPopover.el.contains(target)) return;
      if (target.closest('[data-testid="inbox-button"]')) return;
      this.inboxPopover.close();
    });
    document.addEventListener("pointerdown", (event) => {
      if (!this.activityPopover.isOpen()) return;
      const target = event.target;
      if (!(target instanceof Element) || this.activityPopover.el.contains(target)) return;
      if (target.closest('[data-testid="activity-button"]')) return;
      this.activityPopover.close();
    });
    document.addEventListener("pointerdown", (event) => {
      if (!this.agentsPanel.isOpen()) return;
      const target = event.target;
      if (!(target instanceof Element) || this.agentsPanel.el.contains(target)) return;
      if (target.closest('[data-testid="agents-button"]')) return;
      this.agentsPanel.close();
    });
    document.addEventListener("pointerdown", (event) => {
      if (!this.drawer.isOpen()) return;
      const target = event.target;
      if (!(target instanceof Element) || this.drawer.el.contains(target)) return;
      if (target.closest("dialog") || target.closest('[data-testid="ticket-card"]')) return;
      this.closeTicket();
    });

    this.renderState();
    this.renderBanner();
  }

  start(): void {
    void hasOtherPages().then((shown) => this.headerView.setOtherPages(shown));
    void this.refreshNow(true);
    this.pollTimer = window.setInterval(() => this.tick(), POLL_MS);
  }

  stop(): void {
    if (this.pollTimer !== null) {
      window.clearInterval(this.pollTimer);
      this.pollTimer = null;
    }
  }

  // --- refresh -----------------------------------------------------------

  private tick(): void {
    if (document.visibilityState !== "visible" || this.tokenPrompt) return;
    for (const one of [this.list, this.status, this.inbox, this.activity]) one.poll();
    if (this.detailLoading !== this.state.selectedId) void this.refreshDetail();
  }

  private userRefresh(): void {
    this.authDismissed = false;
    void this.refreshNow(true);
  }

  private async refreshNow(showBusy = false): Promise<void> {
    if (showBusy) this.headerView.setRefreshing(true);
    await Promise.all([this.list.run(), this.refreshDetail(), this.inbox.run(), this.status.run(), this.activity.run()]);
    if (showBusy) this.headerView.setRefreshing(false);
  }

  private async refreshList(): Promise<void> {
    try {
      this.state.tickets = await api.listTickets();
      this.authDismissed = false;
      this.state.loaded = true;
      this.state.listError = null;
      if (this.state.banner?.kind === "refresh") this.state.banner = null;
      this.renderAll();
    } catch (error) {
      const message = errorText(error);
      if (!this.state.loaded) {
        this.state.listError = isAuthError(error) ? "Not authenticated. Set an API token to load tickets." : message;
        this.renderState();
      } else {
        this.setBanner({ kind: "refresh", text: `Couldn't refresh tickets: ${message}` });
      }
    }
  }

  private async refreshDetail(): Promise<void> {
    const id = this.state.selectedId;
    if (!id) return;
    const seq = ++this.detailSeq;
    this.detailLoading = id;
    try {
      const detail = await api.getTicket(id);
      if (seq !== this.detailSeq || this.state.selectedId !== id) return;
      this.state.detail = detail;
      this.state.detailError = null;
      this.drawer.update(detail, null);
    } catch (error) {
      if (seq !== this.detailSeq || this.state.selectedId !== id) return;
      if (error instanceof ApiError && error.status === 404) {
        this.closeTicket();
        this.setBanner({ kind: "action", text: `Ticket #${id} no longer exists.` });
        void this.refreshNow();
        return;
      }
      const message = errorText(error);
      this.state.detailError = message;
      if (!this.state.detail) this.drawer.update(null, message);
    } finally {
      if (seq === this.detailSeq) this.detailLoading = null;
    }
  }

  private async refreshStatus(): Promise<void> {
    try {
      const status = await api.status();
      const agents = status.agents ?? [];
      this.headerView.setAgents(agents.length);
      if (status.workflow !== undefined && status.workflow !== this.state.workflow) {
        this.state.workflow = status.workflow;
        this.renderState();
      }
      if (this.agentsPanel.isOpen()) this.agentsPanel.show(agents, this.state.tickets);
    } catch (error) {
      if (this.agentsPanel.isOpen()) this.agentsPanel.setError(errorText(error));
    }
  }

  private async refreshActivity(): Promise<void> {
    if (!this.activityPopover.isOpen()) return;
    try {
      this.activityEvents = await api.activity();
      this.activityPopover.show(this.activityEvents, this.state.tickets);
    } catch (error) {
      this.activityPopover.setError(errorText(error));
    }
  }

  private async openActivity(): Promise<void> {
    if (this.activityPopover.isOpen()) {
      this.activityPopover.close();
      return;
    }
    if (this.inboxPopover.isOpen()) this.inboxPopover.close();
    if (this.agentsPanel.isOpen()) this.agentsPanel.close();
    this.activityPopover.open();
    void this.activity.run();
  }

  private async openAgents(): Promise<void> {
    if (this.agentsPanel.isOpen()) {
      this.agentsPanel.close();
      return;
    }
    if (this.inboxPopover.isOpen()) this.inboxPopover.close();
    if (this.activityPopover.isOpen()) this.activityPopover.close();
    this.agentsPanel.open();
    void this.status.run();
  }

  private setView(view: ViewMode): void {
    if (this.state.view === view) return;
    this.state.view = view;
    this.headerView.setView(view);
    this.renderState();
  }

  private updateViews(): void {
    const { tickets, selectedId, view, workflow } = this.state;
    // Until the daemon says, a ticket with a workflow record says it is on:
    // the daemon sends none while it is off.
    const workflowOn = workflow ?? tickets.some((ticket) => ticket.workflow);
    if (view === "graph") this.graph.update(tickets, selectedId, workflowOn);
    else this.board.update(tickets, selectedId, workflowOn);
  }

  // An agent that has finished can't be told anything: its ticket can.
  private async reply(peer: string, text: string, ticket: string): Promise<string | undefined> {
    let note: string | undefined;
    try {
      await api.tell(peer, text);
    } catch (error) {
      if (!ticket || !/no such agent|no live agent/i.test(errorText(error))) throw error;
      await api.addComment(ticket, text);
      note = `That agent has finished — posted your reply as a comment on ticket #${ticket}.`;
    }
    void this.inbox.run();
    return note;
  }

  private async openInbox(): Promise<void> {
    if (this.inboxPopover.isOpen()) {
      this.inboxPopover.close();
      return;
    }
    if (this.activityPopover.isOpen()) this.activityPopover.close();
    if (this.agentsPanel.isOpen()) this.agentsPanel.close();
    this.inboxPopover.open();
    if (this.inboxMessages.length === 0) this.inboxPopover.setLoading(true);
    else this.inboxPopover.show(this.inboxMessages, this.inboxUnread);
    void this.inbox.run();
  }

  private async markPeerRead(peer: string): Promise<void> {
    const ids = this.inboxUnread.filter((m) => inboxPeer(m) === peer).map((m) => m.id);
    if (ids.length === 0) return;
    const acked = new Set(ids);
    this.inboxUnread = this.inboxUnread.filter((m) => !acked.has(m.id));
    this.headerView.setUnread(this.inboxUnread.filter((m) => m.answerable !== false).length);
    this.inboxPopover.show(this.inboxMessages, this.inboxUnread);
    try {
      await api.ackInbox(ids);
    } catch {
      // The next poll brings anything still unread back.
    }
  }

  private async refreshInbox(): Promise<void> {
    try {
      if (this.inboxPopover.isOpen()) {
        const [unread, log] = await Promise.all([api.inbox(), api.inboxLog()]);
        const history = log.slice(-200).toSorted((a, b) => a.id - b.id);
        this.inboxMessages = history;
        this.inboxUnread = unread;
        this.inboxPopover.show(history, unread);
        this.headerView.setUnread(unread.filter((m) => m.answerable !== false).length);
        const active = this.inboxPopover.activePeer();
        if (active) await this.markPeerRead(active);
        return;
      }
      const messages = await api.inbox();
      this.inboxUnread = messages;
      this.headerView.setUnread(messages.filter((m) => m.answerable !== false).length);
    } catch (error) {
      if (this.inboxPopover.isOpen()) this.inboxPopover.setError(errorText(error));
    }
  }

  // --- state rendering ---------------------------------------------------

  private renderAll(): void {
    this.headerView.update(this.state.tickets);
    this.renderState();
    this.renderBanner();
  }

  private renderState(): void {
    const { loaded, listError, tickets } = this.state;

    if (!loaded && !listError) {
      this.boardEl.hidden = true;
      this.graph.el.hidden = true;
      this.renderFeedback(
        h(
          "div",
          { class: "state", "data-testid": "loading" },
          h("span", { class: "state__title", text: "Loading tickets…" }),
        ),
      );
      return;
    }

    if (listError && !loaded) {
      this.boardEl.hidden = true;
      this.graph.el.hidden = true;
      this.renderFeedback(
        h(
          "div",
          { class: "state", "data-testid": "error", role: "alert" },
          h("span", { class: "state__title", text: "Couldn't load tickets" }),
          h("span", { class: "state__message", "data-testid": "error-message", text: listError }),
          h(
            "div",
            { class: "state__actions" },
            h(
              "button",
              {
                type: "button",
                class: "btn btn--primary",
                "data-testid": "retry",
                onclick: () => this.userRefresh(),
              },
              "Retry",
            ),
            h(
              "button",
              {
                type: "button",
                class: "btn",
                "data-testid": "error-token",
                onclick: () => void this.openSettings(),
              },
              "Set token",
            ),
          ),
        ),
      );
      return;
    }

    if (tickets.length === 0) {
      this.boardEl.hidden = true;
      this.graph.el.hidden = true;
      this.renderFeedback(
        h(
          "div",
          { class: "state", "data-testid": "empty" },
          h("span", { class: "state__title", text: "No tickets yet" }),
          h("span", { class: "state__message", text: "Create a ticket to get the board moving." }),
          h(
            "button",
            {
              type: "button",
              class: "btn btn--primary",
              "data-testid": "empty-new-ticket",
              onclick: () => this.openCreateDialog(),
            },
            "New ticket",
          ),
        ),
      );
      return;
    }

    clear(this.stateEl);
    const graph = this.state.view === "graph";
    this.boardEl.hidden = graph;
    this.graph.el.hidden = !graph;
    this.updateViews();
  }

  private renderFeedback(node: HTMLElement): void {
    this.stateEl.replaceChildren(node);
  }

  private renderBanner(): void {
    const banner = this.state.banner;
    if (!banner) {
      this.bannerEl.hidden = true;
      return;
    }
    this.bannerText.textContent = banner.text;
    this.bannerLink.hidden = !banner.link;
    if (banner.link) {
      this.bannerLink.href = banner.link.href;
      this.bannerLink.textContent = banner.link.text;
    }
    this.bannerEl.hidden = false;
  }

  private setBanner(banner: Banner | null): void {
    this.state.banner = banner;
    this.renderBanner();
  }

  private findTicket(id: string): Ticket | undefined {
    return this.state.tickets.find((t) => t.id === id);
  }

  // --- selection / drawer ------------------------------------------------

  private openTicket(id: string): void {
    if (this.state.selectedId === id && this.drawer.isOpen()) return;
    this.state.selectedId = id;
    this.state.detail = null;
    this.state.detailError = null;
    this.drawer.show(id);
    this.updateViews();
    void this.refreshDetail();
  }

  private closeTicket(): void {
    if (!this.state.selectedId && !this.drawer.isOpen()) return;
    this.state.selectedId = null;
    this.state.detail = null;
    this.state.detailError = null;
    this.detailSeq++;
    this.drawer.close();
    this.updateViews();
  }

  // --- auth --------------------------------------------------------------

  private async requireToken(background: boolean): Promise<boolean> {
    if (this.tokenPrompt) return this.tokenPrompt;
    if (background && this.authDismissed) return false;
    const saved = await this.promptForToken("The daemon rejected the request (401). Enter an API token to continue.");
    this.authDismissed = !saved;
    return saved;
  }

  private async openSettings(): Promise<void> {
    if (this.tokenPrompt) return;
    const before = getToken();
    const saved = await this.promptForToken();
    if (saved || getToken() !== before) this.userRefresh();
  }

  // Resolves true when a token was saved. One prompt at a time: whatever else
  // is refused meanwhile waits for its answer.
  private promptForToken(reason?: string): Promise<boolean> {
    this.tokenPrompt = tokenDialog({ reason })
      .then((result) => {
        this.headerView.update(this.state.tickets);
        return result.saved && result.token !== null;
      })
      .finally(() => {
        this.tokenPrompt = null;
      });
    return this.tokenPrompt;
  }

  // --- mutations ---------------------------------------------------------

  private openCreateDialog(): void {
    openTicketForm({
      mode: "create",
      onSubmit: async (payload) => {
        await api.createTicket(payload as CreateTicketInput);
        void this.refreshNow();
      },
    });
  }

  private openEditDialog(ticket: Ticket): void {
    let modal: ModalHandle | null = null;
    modal = openTicketForm({
      mode: "edit",
      ticket,
      onSubmit: async (payload) => {
        const { assignee, ...patch } = payload as PatchTicketInput;
        if (Object.keys(patch).length > 0) await api.patchTicket(ticket.id, patch);
        if (assignee !== undefined) await api.assignTicket(ticket.id, assignee);
        void this.refreshNow();
      },
      onDelete: () => {
        void this.deleteTicket(ticket, () => modal?.close());
      },
    });
  }

  private async deleteTicket(ticket: Ticket, onDeleted?: () => void): Promise<void> {
    const confirmed = await confirmDialog({
      title: "Delete ticket",
      message: `Delete ticket #${ticket.id} “${ticket.title}”? This cannot be undone.`,
      confirmLabel: "Delete ticket",
    });
    if (!confirmed) return;
    let deleted: { note?: string } | undefined;
    try {
      deleted = await api.deleteTicket(ticket.id);
    } catch (error) {
      const guarded = error instanceof ApiError && !!error.code && SAFE_DELETION_REFUSALS.has(error.code);
      this.setBanner({
        kind: "action",
        text: `Couldn't delete ticket #${ticket.id}: ${errorText(error)}`,
        link: guarded ? { href: settingsHref(), text: "Open Settings" } : undefined,
      });
      return;
    }
    if (deleted?.note) this.setBanner({ kind: "action", text: deleted.note });
    this.drawer.forget(ticket.id);
    onDeleted?.();
    if (this.state.selectedId === ticket.id) this.closeTicket();
    void this.refreshNow();
  }

  private async decideTicket(id: string, action: "approve" | "request-changes", comment: string, reviewed?: Record<string, string>): Promise<void> {
    try {
      await api.decideTicket(id, action, comment, reviewed);
    } catch (error) {
      // If a PR head moved since the page was drawn, the chart refuses the
      // approval; reload so the page shows the commits that are there now.
      if (error instanceof ApiError && error.status === 409) {
        await Promise.all([this.list.run(), this.refreshDetail()]);
      }
      throw error;
    }
    // Its buttons stay disabled until the ticket shows where it went.
    await Promise.all([this.list.run(), this.refreshDetail()]);
  }

  private async addComment(id: string, body: string): Promise<void> {
    const comment = await api.addComment(id, body);
    // Merge the new comment straight into what is on screen so the thread
    // updates before the (slower) list/detail refresh lands.
    const apply = (ticket: Ticket): Ticket => {
      const existing = ticket.comments ?? [];
      if (existing.some((c) => c.id === comment.id)) return ticket;
      return { ...ticket, comments: [...existing, comment] };
    };
    if (this.state.selectedId === id && this.state.detail) {
      this.state.detail = apply(this.state.detail);
      this.drawer.update(this.state.detail, null);
    }
    this.state.tickets = this.state.tickets.map((t) => (t.id === id ? apply(t) : t));
    void this.refreshNow();
  }
}
