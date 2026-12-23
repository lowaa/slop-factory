import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { api, ApiError, type HarnessRun, type TranscriptEntry } from "../api";
import { h } from "../dom";
import { dateOf } from "../format";
import { markdownElement } from "../markdown";
import "./transcript_panel.scss";

const PAGE = 120;
// How long a followed session waits to be read again once the stream of it has
// stopped, whether it was lost or the session is over.
const RETRY_MS = 2000;
// A stream that brings nothing for this long is opened again: one lost while
// the machine slept or changed networks may never say so.
const QUIET_MS = 45_000;
// Entries that arrive together are drawn together.
const DRAW_MS = 50;

function clock(at?: Timestamp): string {
  return dateOf(at)?.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }) ?? "";
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : "Couldn't load the session";
}

function duration(ms: number): string {
  return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${Math.round(ms)}ms`;
}

// Resolves after a while, or as soon as the signal ends.
function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const done = () => {
      window.clearTimeout(timer);
      signal.removeEventListener("abort", done);
      resolve();
    };
    const timer = window.setTimeout(done, ms);
    signal.addEventListener("abort", done);
  });
}

// A ticket's sessions as the ticket traverses lead/dev/review: one folded
// block per agent, newest open, with a bold break header between role
// boundaries. Each block lazy-loads its own transcript, pages backwards and
// follows it while live.
export class TranscriptPanel {
  readonly el: HTMLElement;
  private readonly scrollHost: () => HTMLElement | null;
  private sessions: HarnessRun[] = [];
  private blocks = new Map<string, SessionTranscript>();
  private opened = new Set<string>();
  private newest = "";
  private active = false;

  constructor(sessions: HarnessRun[], scrollHost: () => HTMLElement | null) {
    this.scrollHost = scrollHost;
    this.el = h("div", { class: "session-list", "data-testid": "transcript" });
    this.setSessions(sessions);
  }

  setSessions(sessions: HarnessRun[]): void {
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
// backwards, and followed until it has the last of it.
export class SessionTranscript {
  readonly el: HTMLElement;
  private readonly agentId: string;
  private readonly scrollHost: () => HTMLElement | null;
  private ended: boolean;
  private entries: TranscriptEntry[] = [];
  private oldest = 0n;
  private newest = 0n;
  private loaded = false;
  private loading = false;
  private loadingEarlier = false;
  private reachedStart = false;
  private error: string | null = null;
  private collapsed = new Set<bigint>();
  private generation = 0;
  // Ends the follow that is running.
  private following: AbortController | null = null;
  private drawing: number | null = null;
  // A read begun after the session ended found nothing new: it is all here.
  private drained = false;
  private active = false;
  private readonly onVisibility = () => this.syncFollowing();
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
    this.syncFollowing();
  }

  resume(): void {
    if (this.active) return;
    this.active = true;
    this.bindHost();
    document.addEventListener("visibilitychange", this.onVisibility);
    if (!this.loaded && !this.loading) {
      void this.loadInitial();
      return;
    }
    this.render();
    this.syncFollowing();
  }

  pause(): void {
    this.active = false;
    this.unbindHost();
    document.removeEventListener("visibilitychange", this.onVisibility);
    this.syncFollowing();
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

  // Follows the session while its block is open and the page is in view: a
  // browser allows an address few connections, across all of its tabs.
  private syncFollowing(): void {
    const wanted = this.active && this.loaded && !this.drained && document.visibilityState === "visible";
    if (wanted && !this.following) {
      this.following = new AbortController();
      void this.keepFollowing(this.following.signal);
    } else if (!wanted && this.following) {
      this.following.abort();
      this.following = null;
    }
  }

  private async keepFollowing(signal: AbortSignal): Promise<void> {
    /* oxlint-disable no-await-in-loop -- each follow carries on from the last */
    while (!signal.aborted) {
      const ended = this.ended;
      const drained = await this.followOnce(signal);
      if (signal.aborted) return;
      // It may have ended meanwhile, with more to come than was read.
      this.drained = drained && ended && this.ended;
      this.syncFollowing();
      await pause(RETRY_MS, signal);
    }
    /* oxlint-enable no-await-in-loop */
  }

  // Reads what the session gains until its stream stops, and whether that was
  // because there is nothing more.
  private async followOnce(signal: AbortSignal): Promise<boolean> {
    const quiet = new AbortController();
    let timer = window.setTimeout(() => quiet.abort(), QUIET_MS);
    let added = false;
    try {
      for await (const entry of api.followTranscript(this.agentId, this.newest, AbortSignal.any([signal, quiet.signal]))) {
        if (signal.aborted) return false;
        window.clearTimeout(timer);
        timer = window.setTimeout(() => quiet.abort(), QUIET_MS);
        if (this.append(entry)) added = true;
      }
      return !added;
    } catch (error) {
      // What is here stays, and the next follow carries on from it. A session
      // that ended without a transcript never gets one.
      return error instanceof ApiError && error.notFound;
    } finally {
      window.clearTimeout(timer);
    }
  }

  private syncBounds(): void {
    if (this.entries.length === 0) {
      this.oldest = 0n;
      this.newest = 0n;
      return;
    }
    this.oldest = this.entries[0].pos;
    this.newest = this.entries[this.entries.length - 1].pos;
    if (this.oldest <= 1n) this.reachedStart = true;
  }

  private async loadInitial(): Promise<void> {
    const gen = ++this.generation;
    this.loading = true;
    this.error = null;
    this.render();
    try {
      const entries = await api.transcriptPage(this.agentId, PAGE);
      if (gen !== this.generation) return;
      this.entries = entries;
      this.loaded = true;
      this.syncBounds();
    } catch (error) {
      if (gen !== this.generation) return;
      if (error instanceof ApiError && error.notFound) {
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
        this.syncFollowing();
      }
    }
  }

  private append(entry: TranscriptEntry): boolean {
    if (entry.pos <= this.newest) return false;
    this.entries.push(entry);
    this.syncBounds();
    this.drawing ??= window.setTimeout(() => {
      this.drawing = null;
      if (this.active) this.renderPreservingScroll();
      else this.render();
    }, DRAW_MS);
    return true;
  }

  private async loadEarlier(): Promise<void> {
    if (this.loadingEarlier || this.reachedStart || this.oldest <= 1n) return;
    const gen = this.generation;
    const host = this.scrollHost();
    this.loadingEarlier = true;
    this.error = null;
    this.render();
    try {
      const entries = await api.transcriptPage(this.agentId, PAGE, this.oldest);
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
        // Measured here, as the session may have grown at its end meanwhile.
        const { scrollTop = 0, scrollHeight = 0 } = host ?? {};
        this.render();
        if (host) host.scrollTop = scrollTop + host.scrollHeight - scrollHeight;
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
      if (this.oldest > 1n && !this.reachedStart) {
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
    const stamp = time ? h("time", { class: "tx__time", title: dateOf(entry.at)?.toISOString(), text: time }) : null;
    switch (entry.kind) {
      case "user":
      case "assistant": {
        const who = entry.kind === "user" ? "User" : "Assistant";
        const body = markdownElement({ class: "tx__body markdown" }, entry.text);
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
        return this.fold(entry, "thinking", "Thinking", entry.text, stamp, "transcript-thinking");
      case "tool_call":
        return this.fold(
          entry,
          "tool-call",
          `Tool call${entry.tool ? ` · ${entry.tool}` : ""}`,
          entry.text,
          stamp,
          "transcript-tool-call",
        );
      case "tool_result":
        return this.fold(
          entry,
          `tool-result${entry.isError ? " tx-fold--error" : ""}`,
          `Tool result${entry.tool ? ` · ${entry.tool}` : ""}${entry.isError ? " · error" : ""}`,
          entry.text,
          stamp,
          "transcript-tool-result",
        );
      case "usage": {
        const u = entry.usage;
        const bits = u
          ? [`in ${u.input}`, `out ${u.output}`, u.cacheRead ? `cache read ${u.cacheRead}` : "", u.cacheWrite ? `cache write ${u.cacheWrite}` : ""].filter(Boolean)
          : [];
        return h("div", { class: "tx tx--usage", "data-testid": "transcript-usage", text: `usage · ${bits.join(" · ")}` });
      }
      case "turn_stats": {
        const s = entry.stats;
        const chips: HTMLElement[] = [];
        if (s) {
          if (s.models.length) {
            chips.push(h("span", { class: "tx-stat tx-stat--model", text: s.models.join(", "), title: "model" }));
          }
          if (s.backends.length) {
            chips.push(h("span", { class: "tx-stat tx-stat--backend", text: `via ${s.backends.join(", ")}`, title: "backend" }));
          }
          if (s.decodeRate) {
            chips.push(h("span", { class: "tx-stat", text: `${Math.round(s.decodeRate)} tok/s`, title: "decode rate" }));
          }
          if (s.ttftMs) {
            chips.push(h("span", { class: "tx-stat", text: `TTFT ${duration(s.ttftMs)}`, title: "time to first token" }));
          }
          if (s.tokens) {
            chips.push(h("span", { class: "tx-stat", text: `${s.tokens} tok`, title: "output tokens" }));
          }
          if (s.cacheHitPercent) {
            chips.push(h("span", { class: "tx-stat", text: `cache ${Math.round(s.cacheHitPercent)}%`, title: "cache hit" }));
          }
          if (s.durationMs) {
            chips.push(h("span", { class: "tx-stat", text: duration(s.durationMs), title: "total duration" }));
          }
        }
        const detail = [
          s?.promptTokens ? `prompt ${s.promptTokens}` : "",
          s?.cachedTokens ? `cached ${s.cachedTokens}` : "",
          s?.computedTokens ? `computed ${s.computedTokens}` : "",
          s?.prefillRate ? `prefill ${Math.round(s.prefillRate)} tok/s` : "",
          s?.prefillMs ? `prefill ${duration(s.prefillMs)}` : "",
          s?.decodeMs ? `decode ${duration(s.decodeMs)}` : "",
          s?.reasoningTokens ? `reasoning ${s.reasoningTokens}` : "",
          s?.streamed ? "streamed" : "",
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
        return h("article", { class: "tx", "data-testid": "transcript-entry" }, h("pre", { class: "tx__pre", text: entry.text }));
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
        "data-tool": entry.tool || undefined,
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
