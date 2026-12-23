import { api, ApiError } from "../api";
import { h } from "../dom";
import { markdownElement } from "../markdown";
import type { TranscriptEntry } from "../types";
import "./transcript_panel.scss";

const PAGE = 120;
const POLL_MS = 2000;

export interface SessionRef {
  agent: string;
  role?: string;
  state?: string;
  started?: string;
  ended?: string;
}

function clock(at?: string): string {
  if (!at) return "";
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : "Couldn't load the session";
}

function duration(ms: number): string {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`;
}

// A ticket's sessions as the ticket traverses lead/dev/review: one folded
// block per agent, newest open, with a bold break header between role
// boundaries. Each block lazy-loads its own transcript, pages backwards and
// polls while live.
export class TranscriptPanel {
  readonly el: HTMLElement;
  private readonly scrollHost: () => HTMLElement | null;
  private sessions: SessionRef[] = [];
  private blocks = new Map<string, SessionTranscript>();
  private opened = new Set<string>();
  private newest = "";
  private active = false;

  constructor(sessions: SessionRef[], scrollHost: () => HTMLElement | null) {
    this.scrollHost = scrollHost;
    this.el = h("div", { class: "session-list", "data-testid": "transcript" });
    this.setSessions(sessions);
  }

  setSessions(sessions: SessionRef[]): void {
    this.sessions = sessions.filter((s) => s.agent);
    const ids = new Set(this.sessions.map((s) => s.agent));
    for (const [agent, transcript] of this.blocks) {
      if (!ids.has(agent)) {
        transcript.destroy();
        this.blocks.delete(agent);
        this.opened.delete(agent);
      }
    }
    const newest = this.sessions.length ? this.sessions[this.sessions.length - 1].agent : "";
    if (newest && newest !== this.newest) {
      this.newest = newest;
      this.opened.add(newest);
    }
    for (const session of this.sessions) {
      const existing = this.blocks.get(session.agent);
      const ended = Boolean(session.ended) || session.state === "done" || session.state === "ended";
      if (existing) existing.setEnded(ended);
      else this.blocks.set(session.agent, new SessionTranscript(session.agent, this.scrollHost, ended));
    }
    this.renderPreservingScroll();
    this.syncActive();
  }

  resume(): void {
    this.active = true;
    this.syncActive();
  }

  pause(): void {
    this.active = false;
    for (const transcript of this.blocks.values()) transcript.pause();
  }

  destroy(): void {
    this.pause();
    for (const transcript of this.blocks.values()) transcript.destroy();
    this.blocks.clear();
  }

  private syncActive(): void {
    for (const session of this.sessions) {
      const transcript = this.blocks.get(session.agent);
      if (!transcript) continue;
      if (this.active && this.opened.has(session.agent)) transcript.resume();
      else transcript.pause();
    }
  }

  private renderPreservingScroll(): void {
    const host = this.scrollHost();
    const top = host?.scrollTop ?? 0;
    this.render();
    if (host) host.scrollTop = top;
  }

  private render(): void {
    if (this.sessions.length === 0) {
      this.el.replaceChildren(
        h("p", { class: "drawer__muted", "data-testid": "transcript-empty", text: "No agent sessions yet." }),
      );
      return;
    }
    const nodes: HTMLElement[] = [];
    this.sessions.forEach((session, index) => {
      const role = (session.role || "agent").toUpperCase();
      const transcript = this.blocks.get(session.agent);
      const open = this.opened.has(session.agent);
      const meta = [
        `session ${index + 1}`,
        session.state || "unknown",
        session.started ? `started ${clock(session.started)}` : "",
        session.ended ? `ended ${clock(session.ended)}` : "",
      ].filter(Boolean);
      const details = h(
        "details",
        {
          class: `session-block${role === "AGENT" ? "" : ` session-block--${role.toLowerCase()}`}`,
          "data-testid": "session-block",
          "data-agent": session.agent,
          "data-role": (session.role || "").toLowerCase(),
          open,
        },
        h(
          "summary",
          { class: "session-break", "data-testid": "session-header" },
          h("span", { class: "session-break__role", text: role }),
          h("span", { class: "session-break__meta", text: meta.join(" · ") }),
        ),
      );
      details.addEventListener("toggle", () => {
        if (details.open) this.opened.add(session.agent);
        else this.opened.delete(session.agent);
        this.syncActive();
      });
      if (transcript) details.append(h("div", { class: "session-block__body" }, transcript.el));
      nodes.push(details);
    });
    this.el.replaceChildren(...nodes);
  }
}

// One agent's transcript: loaded lazily when its block opens, paged
// backwards, and polled for new entries until it has the last of them.
export class SessionTranscript {
  readonly el: HTMLElement;
  private readonly agentId: string;
  private readonly scrollHost: () => HTMLElement | null;
  private ended: boolean;
  private entries: TranscriptEntry[] = [];
  private oldest = 0;
  private newest = 0;
  private loaded = false;
  private loading = false;
  private loadingEarlier = false;
  private reachedStart = false;
  private error: string | null = null;
  private collapsed = new Set<number>();
  private generation = 0;
  private timer: number | null = null;
  // A read begun after the session ended found nothing new: it is all here.
  private drained = false;
  private active = false;
  private host: HTMLElement | null = null;
  private follow = true;
  private readonly onScroll = () => {
    if (this.active) this.follow = this.isAtBottom();
  };

  constructor(agentId: string, scrollHost: () => HTMLElement | null, ended: boolean) {
    this.agentId = agentId;
    this.scrollHost = scrollHost;
    this.ended = ended;
    this.el = h("div", { class: "transcript" });
    this.render();
  }

  setEnded(ended: boolean): void {
    if (this.ended === ended) return;
    this.ended = ended;
    this.drained = false;
    if (this.loaded) this.schedule();
  }

  resume(): void {
    if (this.active) return;
    this.active = true;
    this.bindHost();
    if (!this.loaded && !this.loading) {
      void this.loadInitial();
      return;
    }
    this.render();
    this.schedule();
  }

  pause(): void {
    this.active = false;
    this.unbindHost();
    if (this.timer !== null) {
      window.clearTimeout(this.timer);
      this.timer = null;
    }
  }

  destroy(): void {
    this.pause();
    this.generation++;
  }

  private bindHost(): void {
    const host = this.scrollHost();
    if (this.host === host) return;
    this.unbindHost();
    this.host = host;
    this.host?.addEventListener("scroll", this.onScroll, { passive: true });
    if (this.loaded && this.follow) this.scrollToBottom();
  }

  private unbindHost(): void {
    if (!this.host) return;
    this.host.removeEventListener("scroll", this.onScroll);
    this.host = null;
  }

  private isAtBottom(): boolean {
    const host = this.host;
    if (!host) return true;
    return host.scrollHeight - host.scrollTop - host.clientHeight <= 32;
  }

  private scrollToBottom(): void {
    const host = this.host ?? this.scrollHost();
    if (host) host.scrollTop = host.scrollHeight;
  }

  private schedule(): void {
    if (!this.active || this.drained || this.timer !== null) return;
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
      const entries = await api.transcript(this.agentId, { tail: PAGE });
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
        this.bindHost();
        if (this.follow) this.scrollToBottom();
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
    if (!this.active || this.drained || !this.loaded || this.loading || this.loadingEarlier) return;
    const gen = this.generation;
    const ended = this.ended;
    try {
      const entries =
        this.newest > 0
          ? await api.transcript(this.agentId, { after: this.newest })
          : await api.transcript(this.agentId, { tail: PAGE });
      if (gen !== this.generation) return;
      if (this.append(entries)) this.renderPreservingScroll();
      else this.drained = ended;
    } catch (error) {
      // Keep what we have; the next poll tries again, unless the session
      // ended without a transcript.
      this.drained = ended && error instanceof ApiError && error.status === 404;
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
      const entries = await api.transcript(this.agentId, { before: this.oldest, tail: PAGE });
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
    const host = this.host ?? this.scrollHost();
    const shouldFollow = this.follow || this.isAtBottom();
    const top = host?.scrollTop ?? 0;
    this.render();
    if (!host) return;
    if (shouldFollow) {
      this.follow = true;
      host.scrollTop = host.scrollHeight;
    } else {
      host.scrollTop = top;
    }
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
      nodes.push(h("p", { class: "drawer__muted", "data-testid": "transcript-empty", text: "No transcript entries." }));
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
      case "turn_stats": {
        const s = entry.stats;
        const chips: HTMLElement[] = [];
        if (s) {
          if (s.models?.length) {
            chips.push(h("span", { class: "tx-stat tx-stat--model", text: s.models.join(", "), title: "model" }));
          }
          if (s.backends?.length) {
            chips.push(h("span", { class: "tx-stat tx-stat--backend", text: `via ${s.backends.join(", ")}`, title: "backend" }));
          }
          if (s.decode_rate) {
            chips.push(h("span", { class: "tx-stat", text: `${Math.round(s.decode_rate)} tok/s`, title: "decode rate" }));
          }
          if (s.ttft_ms) {
            chips.push(h("span", { class: "tx-stat", text: `TTFT ${duration(s.ttft_ms)}`, title: "time to first token" }));
          }
          if (s.tokens) {
            chips.push(h("span", { class: "tx-stat", text: `${s.tokens} tok`, title: "output tokens" }));
          }
          if (s.cache_hit_percent) {
            chips.push(h("span", { class: "tx-stat", text: `cache ${Math.round(s.cache_hit_percent)}%`, title: "cache hit" }));
          }
          if (s.duration_ms) {
            chips.push(h("span", { class: "tx-stat", text: duration(s.duration_ms), title: "total duration" }));
          }
        }
        const detail = [
          s?.prompt_tokens ? `prompt ${s.prompt_tokens}` : "",
          s?.cached_tokens ? `cached ${s.cached_tokens}` : "",
          s?.computed_tokens ? `computed ${s.computed_tokens}` : "",
          s?.prefill_rate ? `prefill ${Math.round(s.prefill_rate)} tok/s` : "",
          s?.prefill_ms ? `prefill ${duration(s.prefill_ms)}` : "",
          s?.decode_ms ? `decode ${duration(s.decode_ms)}` : "",
          s?.reasoning_tokens ? `reasoning ${s.reasoning_tokens}` : "",
          s?.streamed !== undefined ? (s.streamed ? "streamed" : "not streamed") : "",
        ]
          .filter(Boolean)
          .join(" · ");
        return h(
          "div",
          {
            class: "tx tx--turn-stats",
            "data-testid": "transcript-turn-stats",
            "data-kind": "turn_stats",
            title: detail || undefined,
          },
          ...chips,
        );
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
    const open = !this.collapsed.has(entry.pos);
    const details = h(
      "details",
      {
        class: `tx tx-fold tx-fold--${variant}`,
        "data-testid": testId,
        "data-pos": String(entry.pos),
        "data-tool": entry.tool,
        open,
      },
      h("summary", { class: "tx-fold__summary" }, h("span", { class: "tx__kind", text: label }), stamp),
      variant === "thinking"
        ? h("div", { class: "tx-fold__thinking", text: body })
        : h("pre", { class: "tx-fold__pre", text: body }),
    );
    if (entry.truncated) {
      details.append(h("p", { class: "tx__truncated", text: `… ${entry.truncated} bytes cut` }));
    }
    details.addEventListener("toggle", () => {
      if (details.open) this.collapsed.delete(entry.pos);
      else this.collapsed.add(entry.pos);
    });
    return details;
  }
}
