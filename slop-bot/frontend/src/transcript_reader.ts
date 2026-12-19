import { Code, ConnectError } from "@connectrpc/connect";
import type { Entry, TranscriptCursor } from "../../webapi/gen/slopbot/web/v1/web_pb";

interface Page {
  entries: Entry[];
  cursor: TranscriptCursor;
  older?: TranscriptCursor;
}

type Batch = Omit<Page, "older"> & { ended: boolean };

export interface TranscriptSource {
  page(signal: AbortSignal, before?: TranscriptCursor): Promise<Page & { ended: boolean }>;
  follow(signal: AbortSignal, after: TranscriptCursor): AsyncIterable<Batch>;
}

export const pageSize = 32;

interface Tail extends Page {
  boundary?: TranscriptCursor;
}

// The API accepts only server-issued cursors. Keep a batch boundary *in*
// the window so that evicted rows are still reachable via 'before'.
function append(tail: Tail, batch: Batch): Tail {
  const { cursor } = batch;
  if (cursor.position <= tail.cursor.position) return tail;
  const entries = tail.entries.concat(batch.entries.filter(e => e.position > tail.cursor.position));
  const boundary = tail.boundary ?? (entries.length >= pageSize ? cursor : undefined);
  if (boundary && cursor.position - boundary.position >= pageSize) {
    return { entries: entries.filter(e => e.position >= boundary.position), older: boundary, cursor, boundary: cursor };
  }
  return { entries, older: tail.older, boundary, cursor };
}

type Status = "Loading" | "Live" | "Ended" | "Offline" | "Reconnecting" | "Worker unavailable";

export interface Reading {
  status: Status;
  tail?: Tail;
  paused?: { pages: Page[]; seen: TranscriptCursor };
  paging?: "older" | "newer";
  pageError?: boolean;
  revision: number;
}

export class TranscriptReader {
  private readonly source: TranscriptSource;
  private state: Reading = { status: "Loading", revision: 0 };
  private stream?: AbortController;
  private history?: AbortController;
  private timer?: number;
  private delay = 500;
  private frame?: number;
  private notify?: (reading: Reading) => void;

  constructor(source: TranscriptSource) {
    this.source = source;
  }

  private update(change: Partial<Reading>) {
    this.state = { ...this.state, ...change };
    // Coalesce bursts before React, including when a background tab stops painting.
    this.frame ??= requestAnimationFrame(() => {
      this.frame = undefined;
      this.notify?.(this.state);
    });
  }

  watch(notify: (reading: Reading) => void) {
    this.notify = notify;
    this.connect();
    document.addEventListener("visibilitychange", this.connect);
    window.addEventListener("online", this.connect);
    window.addEventListener("offline", this.connect);
    window.addEventListener("pagehide", this.stop);
    window.addEventListener("pageshow", this.connect);
    return () => {
      this.stop();
      this.notify = undefined;
      if (this.frame !== undefined) cancelAnimationFrame(this.frame);
      this.frame = undefined;
      document.removeEventListener("visibilitychange", this.connect);
      window.removeEventListener("online", this.connect);
      window.removeEventListener("offline", this.connect);
      window.removeEventListener("pagehide", this.stop);
      window.removeEventListener("pageshow", this.connect);
    };
  }

  private stop = () => {
    clearTimeout(this.timer);
    this.stream?.abort();
    this.history?.abort();
    if (this.state.paging) this.update({ paging: undefined });
  };

  connect = () => {
    this.stop();
    if (document.hidden || this.state.status === "Ended") return;
    if (!navigator.onLine) {
      this.update({ status: "Offline" });
      return;
    }
    this.stream = new AbortController();
    this.update({ status: this.state.tail ? "Reconnecting" : "Loading" });
    void this.read(this.stream.signal);
  };

  private reset() {
    this.stop();
    this.update({ tail: undefined, paused: undefined, pageError: false, revision: this.state.revision + 1, status: "Loading" });
    this.connect();
  }

  private armDeadline() {
    // Checkpoints arrive every five seconds even when the worker is idle.
    clearTimeout(this.timer);
    this.timer = window.setTimeout(this.connect, 15000);
  }

  private async read(signal: AbortSignal) {
    try {
      let tail = this.state.tail;
      if (!tail) {
        const page = await this.source.page(signal);
        if (signal.aborted) return;
        tail = { ...page, boundary: page.entries.length >= pageSize ? page.cursor : undefined };
        this.update({ tail, status: page.ended ? "Ended" : "Live" });
        if (page.ended) return;
      }
      this.armDeadline();
      for await (const batch of this.source.follow(signal, tail.cursor)) {
        if (signal.aborted) return;
        this.armDeadline();
        this.delay = 500;
        tail = append(tail, batch);
        this.update({ tail, status: batch.ended ? "Ended" : "Live" });
        if (batch.ended) {
          clearTimeout(this.timer);
          return;
        }
      }
    } catch (error) {
      if (signal.aborted) return;
      clearTimeout(this.timer);
      const { code } = ConnectError.from(error);
      if (code === Code.OutOfRange) return this.reset();
      if (code === Code.NotFound) {
        this.update({ status: "Worker unavailable" });
        return;
      }
    }
    if (!signal.aborted) {
      this.update({ status: "Reconnecting" });
      clearTimeout(this.timer);
      this.timer = window.setTimeout(this.connect, this.delay);
      this.delay = Math.min(this.delay * 2, 10000);
    }
  }

  pause({ tail: page, revision }: Reading) {
    if (!page || this.state.paused || revision !== this.state.revision) return;
    this.update({ paused: { pages: [page], seen: page.cursor } });
  }

  latest() {
    this.history?.abort();
    this.update({ paused: undefined, paging: undefined, pageError: false });
  }

  async load(direction: "older" | "newer") {
    const { paused, paging } = this.state;
    if (!paused || paging) return;
    const { pages, seen } = paused;
    const controller = new AbortController();
    this.history = controller;
    const { signal } = controller;
    this.update({ paging: direction, pageError: false });
    try {
      // Keep the adjacent page mounted as the scroll anchor in either direction.
      const first = pages[0];
      const last = pages.at(-1)!;
      const next = direction === "older"
        ? [await this.source.page(signal, first.older), first]
        : [last, await this.nextPage(signal, last, seen)];
      if (!signal.aborted) this.update({ paused: { ...paused, pages: next }, paging: undefined });
    } catch (error) {
      if (signal.aborted) return;
      if (ConnectError.from(error).code === Code.OutOfRange) this.reset();
      else this.update({ pageError: true, paging: undefined });
    } finally {
      controller.abort();
    }
  }

  private async nextPage(signal: AbortSignal, last: Page, seen: TranscriptCursor): Promise<Page> {
    // Backscroll has only a backwards token. Reuse the stream for one
    // forward batch, independently of the live stream and its checkpoint.
    const deadline = AbortSignal.timeout(15000);
    for await (const batch of this.source.follow(AbortSignal.any([signal, deadline]), last.cursor)) {
      const entries = batch.entries.filter(e => e.position > last.cursor.position && e.position <= seen.position);
      if (!entries.length) break;
      const cursor = batch.cursor.position > seen.position ? seen : batch.cursor;
      return { cursor, older: last.cursor, entries: [last.entries.at(-1)!, ...entries] };
    }
    throw new Error("Missing history");
  }
}
