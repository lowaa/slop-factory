import { api, ApiError } from "../api";
import { h } from "../dom";
import { markdownElement } from "../markdown";
import type { TranscriptEntry } from "../types";
import "./transcript_panel.scss";

const PAGE = 120;
const POLL_MS = 2000;

function clock(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : "Couldn't load the session";
}

// The Session tab: the ticket's latest harness transcript (Pi/Claude JSONL
// normalised by the daemon), loaded lazily, paged backwards and polled for
// new entries while the tab is visible.
export class TranscriptPanel {
  readonly el: HTMLElement;
  private readonly ticketId: string;
  private readonly scrollHost: () => HTMLElement | null;
  private entries: TranscriptEntry[] = [];
  private oldest = 0;
  private newest = 0;
  private loaded = false;
  private loading = false;
  private loadingEarlier = false;
  private reachedStart = false;
  private error: string | null = null;
  private expanded = new Set<number>();
  private generation = 0;
  private timer: number | null = null;
  private active = false;

  constructor(ticketId: string, scrollHost: () => HTMLElement | null) {
    this.ticketId = ticketId;
    this.scrollHost = scrollHost;
    this.el = h("div", { class: "transcript", "data-testid": "transcript" });
  }

  resume(): void {
    if (this.active) return;
    this.active = true;
    if (!this.loaded && !this.loading) {
      void this.loadInitial();
      return;
    }
    this.render();
    this.schedule();
  }

  pause(): void {
    this.active = false;
    if (this.timer !== null) {
      window.clearTimeout(this.timer);
      this.timer = null;
    }
  }

  destroy(): void {
    this.pause();
    this.generation++;
  }

  private schedule(): void {
    if (!this.active || this.timer !== null) return;
    this.timer = window.setTimeout(() => {
      this.timer = null;
      void this.poll().finally(() => this.schedule());
    }, POLL_MS);
  }

  private syncBounds(): void {
    if (this.entries.length === 0) {
      this.oldest = 0;
      this.newest = 0;
      return;
    }
    this.oldest = this.entries[0].pos;
    this.newest = this.entries[this.entries.length - 1].pos;
    if (this.oldest <= 1) this.reachedStart = true;
  }

  private async loadInitial(): Promise<void> {
    const gen = ++this.generation;
    this.loading = true;
    this.error = null;
    this.render();
    try {
      const entries = await api.transcript(this.ticketId, { tail: PAGE });
      if (gen !== this.generation) return;
      this.entries = entries;
      this.loaded = true;
      this.syncBounds();
    } catch (error) {
      if (gen !== this.generation) return;
      if (error instanceof ApiError && error.status === 404) {
        this.entries = [];
        this.loaded = true;
        this.syncBounds();
      } else {
        this.error = errorText(error);
      }
    } finally {
      if (gen === this.generation) {
        this.loading = false;
        this.render();
        this.schedule();
      }
    }
  }

  private append(entries: TranscriptEntry[]): boolean {
    let added = false;
    for (const entry of entries) {
      if (entry.pos <= this.newest) continue;
      this.entries.push(entry);
      this.newest = entry.pos;
      if (!this.oldest) this.oldest = entry.pos;
      added = true;
    }
    if (added) this.syncBounds();
    return added;
  }

  private async poll(): Promise<void> {
    if (!this.active || !this.loaded || this.loading || this.loadingEarlier) return;
    const gen = this.generation;
    try {
      const entries =
        this.newest > 0
          ? await api.transcript(this.ticketId, { after: this.newest })
          : await api.transcript(this.ticketId, { tail: PAGE });
      if (gen !== this.generation) return;
      if (this.append(entries)) this.renderPreservingScroll();
    } catch {
      // Keep what we have; the next poll or the Retry button tries again.
    }
  }

  private async loadEarlier(): Promise<void> {
    if (this.loadingEarlier || this.reachedStart || this.oldest <= 1) return;
    const gen = this.generation;
    const host = this.scrollHost();
    const beforeHeight = host?.scrollHeight ?? 0;
    this.loadingEarlier = true;
    this.error = null;
    this.render();
    try {
      const entries = await api.transcript(this.ticketId, { before: this.oldest, tail: PAGE });
      if (gen !== this.generation) return;
      const have = new Set(this.entries.map((entry) => entry.pos));
      const earlier = entries.filter((entry) => !have.has(entry.pos));
      if (earlier.length === 0) {
        this.reachedStart = true;
      } else {
        this.entries = [...earlier, ...this.entries];
        this.syncBounds();
      }
    } catch (error) {
      if (gen !== this.generation) return;
      this.error = errorText(error);
    } finally {
      if (gen === this.generation) {
        this.loadingEarlier = false;
        this.render();
        if (host) host.scrollTop += host.scrollHeight - beforeHeight;
      }
    }
  }

  private renderPreservingScroll(): void {
    const host = this.scrollHost();
    const top = host?.scrollTop ?? 0;
    this.render();
    if (host) host.scrollTop = top;
  }

  private render(): void {
    const nodes: HTMLElement[] = [];
    if (this.loading && !this.loaded) {
      nodes.push(h("p", { class: "drawer__placeholder", "data-testid": "transcript-loading", text: "Loading session…" }));
    } else if (this.error && this.entries.length === 0) {
      nodes.push(
        h(
          "div",
          { class: "transcript__error", "data-testid": "transcript-error" },
          h("p", { text: `Couldn't load the session: ${this.error}` }),
          h("button", { type: "button", class: "btn btn--small", onclick: () => void this.loadInitial() }, "Retry"),
        ),
      );
    } else if (this.loaded && this.entries.length === 0) {
      nodes.push(h("p", { class: "drawer__muted", "data-testid": "transcript-empty", text: "No session transcript yet." }));
    } else if (this.entries.length > 0) {
      if (this.oldest > 1 && !this.reachedStart) {
        nodes.push(
          h(
            "div",
            { class: "transcript__more" },
            h(
              "button",
              {
                type: "button",
                class: "btn btn--small",
                "data-testid": "transcript-load-earlier",
                disabled: this.loadingEarlier,
                onclick: () => void this.loadEarlier(),
              },
              this.loadingEarlier ? "Loading…" : "Load earlier",
            ),
          ),
        );
      }
      for (const entry of this.entries) nodes.push(this.renderEntry(entry));
      if (this.error) {
        nodes.push(h("p", { class: "drawer__error", "data-testid": "transcript-error", text: this.error }));
      }
    }
    this.el.replaceChildren(...nodes);
  }

  private renderEntry(entry: TranscriptEntry): HTMLElement {
    const time = clock(entry.at);
    const stamp = time ? h("time", { class: "tx__time", title: entry.at, text: time }) : null;
    switch (entry.kind) {
      case "user":
      case "assistant": {
        const who = entry.kind === "user" ? "User" : "Assistant";
        const body = markdownElement({ class: "tx__body markdown" }, entry.text ?? "");
        if (entry.truncated) {
          body.append(h("p", { class: "tx__truncated", text: `… ${entry.truncated} bytes cut` }));
        }
        return h(
          "article",
          { class: `tx tx--${entry.kind}`, "data-testid": "transcript-entry", "data-kind": entry.kind },
          h("header", { class: "tx__head" }, h("span", { class: "tx__kind", text: who }), stamp),
          body,
        );
      }
      case "thinking":
        return this.fold(entry, "thinking", "Thinking", entry.text ?? "", stamp, "transcript-thinking");
      case "tool_call":
        return this.fold(
          entry,
          "tool-call",
          `Tool call${entry.tool ? ` · ${entry.tool}` : ""}`,
          entry.text ?? "",
          stamp,
          "transcript-tool-call",
        );
      case "tool_result":
        return this.fold(
          entry,
          `tool-result${entry.is_error ? " tx-fold--error" : ""}`,
          `Tool result${entry.tool ? ` · ${entry.tool}` : ""}${entry.is_error ? " · error" : ""}`,
          entry.text ?? "",
          stamp,
          "transcript-tool-result",
        );
      case "usage": {
        const u = entry.usage;
        const bits = u
          ? [`in ${u.input}`, `out ${u.output}`, u.cache_read ? `cache read ${u.cache_read}` : "", u.cache_write ? `cache write ${u.cache_write}` : ""].filter(Boolean)
          : [];
        return h("div", { class: "tx tx--usage", "data-testid": "transcript-usage", text: `usage · ${bits.join(" · ")}` });
      }
      default:
        return h("article", { class: "tx", "data-testid": "transcript-entry" }, h("pre", { class: "tx__pre", text: entry.text ?? "" }));
    }
  }

  private fold(
    entry: TranscriptEntry,
    variant: string,
    label: string,
    body: string,
    stamp: HTMLElement | null,
    testId: string,
  ): HTMLElement {
    const open = this.expanded.has(entry.pos);
    const details = h(
      "details",
      { class: `tx tx-fold tx-fold--${variant}`, "data-testid": testId, "data-pos": String(entry.pos), open },
      h("summary", { class: "tx-fold__summary" }, h("span", { class: "tx__kind", text: label }), stamp),
      variant === "thinking"
        ? h("div", { class: "tx-fold__thinking", text: body })
        : h("pre", { class: "tx-fold__pre", text: body }),
    );
    if (entry.truncated) {
      details.append(h("p", { class: "tx__truncated", text: `… ${entry.truncated} bytes cut` }));
    }
    details.addEventListener("toggle", () => {
      if (details.open) this.expanded.add(entry.pos);
      else this.expanded.delete(entry.pos);
    });
    return details;
  }
}
