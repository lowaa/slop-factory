import { Code, ConnectError } from "@connectrpc/connect";
import { Reconnector, type Heard } from "./reconnector";
import type { ArtifactRef, Chat } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { Entry, TranscriptCursor } from "../../webapi/gen/slopbot/web/v1/web_pb";

export type TranscriptEntry = Entry & { artifacts?: ArtifactRef[] };

interface Page {
  chat?: Chat;
  entries: TranscriptEntry[];
  cursor: TranscriptCursor;
  older?: TranscriptCursor;
}

type Batch = Omit<Page, "older"> & { ended: boolean };

export interface TranscriptSource {
  unavailable?: "Chat unavailable";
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
  const { cursor, chat } = batch;
  // Chat checkpoints carry turn changes even when no rows were appended.
  if (cursor.position <= tail.cursor.position) return chat ? { ...tail, chat } : tail;
  const entries = tail.entries.concat(batch.entries.filter(e => e.position > tail.cursor.position));
  const boundary = tail.boundary ?? (entries.length >= pageSize ? cursor : undefined);
  if (boundary && cursor.position - boundary.position >= pageSize) {
    return { chat, entries: entries.filter(e => e.position >= boundary.position), older: boundary, cursor, boundary: cursor };
  }
  return { chat, entries, older: tail.older, boundary, cursor };
}

type Status = "Loading" | "Live" | "Ended" | "Offline" | "Reconnecting" | "Worker unavailable" | "Chat unavailable";

export interface Reading {
  status: Status;
  tail?: Tail;
  paused?: { pages: Page[]; seen: TranscriptCursor };
  paging?: "older" | "newer";
  pageError?: boolean;
  revision: number;
}

export interface Bookmark {
  paused?: Reading["paused"];
  top?: number;
}

export class TranscriptReader {
  private readonly source: TranscriptSource;
  private state: Reading = { status: "Loading", revision: 0 };
  private readonly link: Reconnector;
  private history?: AbortController;
  private frame?: number;
  private notify?: (reading: Reading) => void;

  constructor(source: TranscriptSource, bookmark?: Bookmark) {
    this.state.paused = bookmark?.paused;
    this.source = source;
    this.link = new Reconnector({
      read: (signal, heard) => this.read(signal, heard),
      status: status => this.update({ status: this.statusOf(status) }),
      failed: error => this.failed(error),
      finished: () => this.state.status === "Ended",
      stopped: () => {
        this.history?.abort();
        if (this.state.paging) this.update({ paging: undefined });
      },
    });
  }

  private statusOf(status: "connecting" | "offline" | "lost"): Status {
    if (status === "offline") return "Offline";
    return status === "lost" || this.state.tail ? "Reconnecting" : "Loading";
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
    const stop = this.link.watch();
    return () => {
      stop();
      this.notify = undefined;
      if (this.frame !== undefined) cancelAnimationFrame(this.frame);
      this.frame = undefined;
    };
  }

  connect = () => { this.link.connect(); };

  private clear() {
    this.update({ tail: undefined, paused: undefined, pageError: false, revision: this.state.revision + 1, status: "Loading" });
  }

  private unavailable() {
    if (this.source.unavailable) this.update({ status: this.source.unavailable, paused: undefined, tail: undefined });
    else this.update({ status: "Worker unavailable" });
  }

  private failed(error: unknown) {
    const { code } = ConnectError.from(error);
    if (code === Code.OutOfRange) {
      this.clear();
      return "restart";
    }
    if (code !== Code.NotFound) return "retry";
    this.unavailable();
    return "stop";
  }

  private async read(signal: AbortSignal, heard: Heard) {
    let tail = this.state.tail;
    if (!tail) {
      const page = await this.source.page(signal);
      if (signal.aborted) return false;
      tail = { ...page, boundary: page.entries.length >= pageSize ? page.cursor : undefined };
      this.update({ tail, status: page.ended ? "Ended" : "Live" });
      if (page.ended) return true;
    }
    heard.expect();
    for await (const batch of this.source.follow(signal, tail.cursor)) {
      if (signal.aborted) return false;
      heard.batch();
      tail = append(tail, batch);
      this.update({ tail, status: batch.ended ? "Ended" : "Live" });
      if (batch.ended) return true;
    }
    return false;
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
      if (ConnectError.from(error).code === Code.OutOfRange) {
        this.clear();
        this.connect();
      } else this.update({ pageError: true, paging: undefined });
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
