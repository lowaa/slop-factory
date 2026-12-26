import { Component, memo, useLayoutEffect, useMemo, useState } from "react";
import Button from "@slop-factory/ui/button";
import MarkdownView from "@slop-factory/ui/markdown_view";
import { ArrowDown, Copy, Pause, Terminal } from "lucide-react";
import { Follower } from "./follower";
import { Gallery } from "./gallery";
import { TranscriptReader, type Bookmark, type TranscriptEntry, type Reading, type TranscriptSource } from "./transcript_reader";
import { chatLink } from "./chat_link";
import "./transcript.scss";

function CopyText({ text }: { text: string }) {
  const [label, setLabel] = useState("Copy");
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setLabel("Copied");
    } catch {
      setLabel("Copy failed");
    }
  }
  return (
    <Button size="sm" variant="ghost" onClick={() => void copy()}>
      <Copy size={14} aria-hidden /><span aria-live="polite">{label}</span>
    </Button>
  );
}

const clock = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });
const labels: Record<string, string> = {
  tool: "Tool", system: "System", assistant: "Assistant", user: "User", tool_call: "Tool call", tool_result: "Tool output", usage: "Tokens",
};

function roleLabel(suggestion: boolean, kind: string) {
  return suggestion ? "Assistant suggestion" : labels[kind] ?? kind;
}

const Row = memo(function Row({ entry, pause, chat }: { entry: TranscriptEntry; chat: boolean; pause: () => void }) {
  const { position, kind, text, tool, isError, truncated, at } = entry;
  const suggestion = chat && kind === "assistant";
  return (
    <article className="event" data-position={String(position)} data-kind={kind}>
      <header>
        {tool && <Terminal size={16} aria-hidden />}
        <strong>{roleLabel(suggestion, kind)}{tool && ` · ${tool}`}</strong>
        {isError && <b>Failed</b>}
        {at && <time dateTime={at} title={at}>{clock.format(new Date(at))}</time>}
        {text && <CopyText text={text} />}
      </header>
      {kind === "usage" && (
        <div>{String(entry.inputTokens)} in · {String(entry.outputTokens)} out · {String(entry.cacheRead)} cached · {String(entry.cacheWrite)} written</div>
      )}
      {kind === "tool_result" ? (
        <details onToggle={event => { if (event.currentTarget.open) pause(); }}>
          <summary>Output{truncated && " (truncated)"}</summary>
          <pre>{text || "No output"}</pre>
        </details>
      ) : text && (
        <>
          <MarkdownView text={text} renderLink={suggestion ? chatLink : undefined} />
          {truncated && <em>Message truncated</em>}
        </>
      )}
      {/* oxlint-disable-next-line react/no-array-index-key -- Ordered immutable inputs may repeat a revision. */}
      {entry.artifacts?.map((ref, index) => <Gallery key={ref.revisionId + "-" + index} artifact={ref} />)}
    </article>
  );
});

function rows({ tail, paused }: Reading) {
  if (!paused) return tail?.entries ?? [];
  const [first, second] = paused.pages;
  // Forward pages include the preceding boundary entry for backscroll.
  return second ? first.entries.concat(second.entries.filter(e => e.position > first.cursor.position)) : first.entries;
}

// Whether there is more between what is shown and where the reader paused.
function unloaded({ pages, seen }: NonNullable<Reading["paused"]>) {
  return pages.at(-1)!.cursor.position < seen.position;
}

interface ViewportProps {
  reading: Reading;
  reader: TranscriptReader;
  bookmark?: Bookmark;
}

// Measure before React swaps pages. The reader may have moved or expanded
// output while the request was in flight.
class Viewport extends Component<ViewportProps> {
  private node: HTMLElement | null = null;

  private follower?: Follower;

  override componentDidMount() {
    const node = this.node!;
    const { bookmark, reading } = this.props;
    if (reading.paused && bookmark) node.scrollTop = bookmark.top ?? node.scrollHeight;
    this.follower = new Follower(node, !reading.paused, this.moved);
  }

  override componentWillUnmount() {
    this.follower?.close();
    const { bookmark, reading } = this.props;
    if (bookmark) {
      bookmark.paused = reading.paused;
      if (this.node?.clientHeight) bookmark.top = this.node.scrollTop;
    }
  }

  override getSnapshotBeforeUpdate(previous: ViewportProps) {
    const next = this.props.reading.paused;
    if (!next || previous.reading.paused === next) return null;
    const pages = previous.reading.paused?.pages;
    const position = next.pages[0] === pages?.at(-1)
      ? next.pages[0].cursor.position
      : next.pages[1]?.entries[0]?.position;
    const row = this.node?.querySelector(`[data-position="${position}"]`);
    return row ? { row, top: row.getBoundingClientRect().top } : null;
  }

  override componentDidUpdate({ reading: { paused: before } }: ViewportProps, _state: unknown, anchor: { row: Element; top: number } | null) {
    const { paused } = this.props.reading;
    if (anchor) {
      this.node!.scrollTop += anchor.row.getBoundingClientRect().top - anchor.top;
      this.follower!.follow(false);
    } else if (!paused !== !before) this.follower!.follow(!paused);
    else this.follower!.settle();
  }

  private pause = () => {
    this.follower!.follow(false);
    this.props.reader.pause(this.props.reading);
  };

  // By the user's own scrolling.
  private moved = (following: boolean) => {
    const { reader, reading } = this.props;
    if (!following) reader.pause(reading);
    // The end of a page in the middle of the history isn't the latest.
    else if (!reading.paused || !unloaded(reading.paused)) reader.latest();
  };

  private scroll = () => {
    const node = this.node!;
    if (this.props.bookmark && node.clientHeight) this.props.bookmark.top = node.scrollTop;
    this.follower!.scrolled();
  };

  override render() {
    const { reading, reader } = this.props;
    const { paused, tail, paging, status, revision } = reading;
    const older = (paused?.pages[0] ?? tail)?.older;
    const newer = paused && unloaded(paused);
    const load = (direction: "older" | "newer") => {
      reader.pause(reading);
      void reader.load(direction);
    };
    return (
      // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- Keyboard users need to scroll the transcript independently.
      <section className="events" tabIndex={0} aria-label="Transcript" ref={node => { this.node = node; }}
        onScroll={this.scroll}>
        <div className="event-list" key={revision}>
          {older && <Button disabled={!!paging} onClick={() => load("older")}>Load older</Button>}
          {tail && !tail.entries.length && <p>{tail.chat ? "Send a message to begin." : status === "Ended" ? "Empty transcript" : "Waiting for output…"}</p>}
          {rows(reading).map(entry => <Row chat={!!tail?.chat} key={entry.position} entry={entry} pause={this.pause} />)}
          {newer && <Button disabled={!!paging} onClick={() => load("newer")}>Load newer</Button>}
        </div>
      </section>
    );
  }
}

function Controls({ reading, reader }: ViewportProps) {
  const { status, paused, tail } = reading;
  const unseen = tail && paused ? tail.cursor.position - paused.seen.position : 0n;
  const newLabel = tail?.chat ? "New messages" : `${unseen} new`;
  return (
    <div className="transcript-bar">
      <output data-status={status}>
        {status === "Live" && paused ? "Follow paused" : status + (paused ? " · Paused" : "")}
      </output>
      {(status === "Offline" || status === "Reconnecting" || status.endsWith("unavailable")) &&
        <Button variant="ghost" size="sm" onClick={reader.connect}>Retry</Button>}
      {tail && (paused ? (
        <Button variant="tonal" size="sm" onClick={() => reader.latest()}>
          <ArrowDown aria-hidden size={16} />Jump to latest{unseen > 0n && ` (${newLabel})`}
        </Button>
      ) : status !== "Ended" && (
        <Button variant="ghost" size="sm" onClick={() => reader.pause(reading)}>
          <Pause aria-hidden size={16} />Pause
        </Button>
      ))}
    </div>
  );
}

export function TranscriptPanel({ reading, reader, bookmark }: ViewportProps) {
  const { pageError, revision } = reading;
  return (
    <div className="transcript">
      <Controls reading={reading} reader={reader} />
      {revision > 0 && <small>History changed. Reloaded from the latest page.</small>}
      {pageError && <small role="alert">Couldn’t load this page. Try again.</small>}
      <Viewport bookmark={bookmark} reading={reading} reader={reader} />
    </div>
  );
}

function View({ source }: { source: TranscriptSource }) {
  const [reading, setReading] = useState<Reading>({ status: "Loading", revision: 0 });
  const reader = useMemo(() => new TranscriptReader(source), [source]);
  useLayoutEffect(() => reader.watch(setReading), [reader]);
  return <TranscriptPanel reading={reading} reader={reader} />;
}

export function Transcript({ id, source }: { id: string; source: TranscriptSource }) {
  return <View key={id} source={source} />;
}
