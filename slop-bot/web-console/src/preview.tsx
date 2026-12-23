import { Component, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import MarkdownView from "@slop-factory/ui/markdown_view";
import Button from "@slop-factory/ui/button";
import type { Media } from "../../webapi/gen/slopbot/web/v1/media_pb";

import { csvRows, inspect, mediaUrl } from "./preview_data";

function DocumentText({ item, text }: { item: Media; text: string }) {
  const [raw, setRaw] = useState(false);
  const extension = item.displayName.split(".").at(-1)?.toLowerCase();
  function formatted() {
    if (!raw && (extension === "md" || extension === "markdown") && text.length <= 32768) return <MarkdownView text={text} />;
    if (!raw && extension === "json") {
      try {
        const parsed: unknown = JSON.parse(text);
        // Keep duplicate keys and large integer literals exact.
        const compact = JSON.stringify(parsed);
        const original = text.replace(/"(?:[^"\\]|\\.)*"|\s+/g, token => token.startsWith('"') ? token : "");
        if (compact === original && compact.length <= 16384) return <pre><code>{JSON.stringify(parsed, null, 2)}</code></pre>;
      } catch {
        return <pre><code>{text}</code></pre>;
      }
    }
    if (!raw && extension === "csv") {
      const rows = csvRows(text);
      if (rows) return (
        <table aria-label={item.displayName}>
          {/* oxlint-disable-next-line react/no-array-index-key -- Coordinates identify immutable cells, including duplicate rows. */}
          <tbody>{rows.map((row, i) => <tr key={i}>{row.map((value, j) => <td key={j}>{value}</td>)}</tr>)}</tbody>
        </table>
      );
    }
    return <pre><code>{text}</code></pre>;
  }
  return <>
    <Button size="sm" onClick={() => setRaw(!raw)}>{raw ? "Preview" : "Show source"}</Button>
    {formatted()}
  </>;
}

const fallback = <p>Preview unavailable. Download to open locally.</p>;

class RenderGuard extends Component<{ children: ReactNode }> {
  override state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  override render() { return this.state.failed ? fallback : this.props.children; }
}

export function Preview({ item }: { item: Media }) {
  const [failed, setFailed] = useState(false);
  const query = useQuery({
    queryKey: ["preview", item.ticket, item.id], gcTime: 0,
    queryFn: ({ signal }) => inspect(item, signal),
  });
  if (query.isPending) return <output>Opening preview…</output>;
  if (query.isError) return <p role="alert">Couldn’t load preview. <Button onClick={() => void query.refetch()}>Retry</Button></p>;
  if (failed) return fallback;
  const { type, text } = query.data;
  const props = { src: mediaUrl(item, "content"), onError: () => setFailed(true) };
  if (type.startsWith("image/")) return <img {...props} alt={item.displayName} />;
  // oxlint-disable-next-line jsx-a11y/media-has-caption -- User files have no separate caption track.
  if (type.startsWith("audio/")) return <audio {...props} controls preload="metadata" aria-label={item.displayName} />;
  // oxlint-disable-next-line jsx-a11y/media-has-caption -- User files have no separate caption track.
  if (type.startsWith("video/")) return <video {...props} controls playsInline preload="metadata" aria-label={item.displayName} />;
  if (type === "pdf") return <p>PDF preview requires an isolated viewer. Download to open locally.</p>;
  if (type === "large") return <p>Text previews are limited to 128 KiB. Download for the full file.</p>;
  if (text === undefined) return fallback;
  return <RenderGuard><DocumentText item={item} text={text} /></RenderGuard>;
}
