import type { Media } from "../../webapi/gen/slopbot/web/v1/media_pb";

export function mediaUrl({ ticket, id }: Media, mode: "download" | "content") {
  const scope = ticket ? "tickets/" + encodeURIComponent(ticket) : "attachments";
  return "/media/" + scope + "/" + encodeURIComponent(id) + "/" + mode;
}

export async function inspect(item: Media, signal: AbortSignal) {
  const url = mediaUrl(item, "content");
  const options = { signal, cache: "no-store", redirect: "error", mode: "same-origin" } as const;
  const head = await fetch(url, { ...options, method: "HEAD" });
  if (!head.ok) throw new Error();
  const type = head.headers.get("Content-Type") ?? "";
  if (/^(image|audio|video)\//.test(type)) return { type };
  if (/\.pdf$/i.test(item.displayName)) return { type: "pdf" };
  if (item.size > 131072n) return { type: "large" };
  const response = await fetch(url, options);
  if (!response.ok) throw new Error();
  const bytes = await response.arrayBuffer();
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    if (!text.includes("\0") && !text.startsWith("%PDF-")) return { type: "text", text };
  } catch {
    // An unknown binary format is still downloadable.
  }
  return { type: "binary" };
}

// Bound the table separately from the byte limit. A small file of commas
// can otherwise expand to hundreds of thousands of DOM nodes.
export function csvRows(text: string) {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  const source = text.replaceAll("\r\n", "\n").replaceAll("\r", "\n");
  for (let i = 0; i < source.length; i++) {
    const char = source[i];
    if (char === '"') {
      if (quoted && source[i + 1] === '"') {
        field += '"';
        i++;
      } else quoted = !quoted;
    } else if (!quoted && (char === "," || char === "\n")) {
      row.push(field);
      field = "";
      if (row.length > 40) return undefined;
      if (char === "\n") {
        rows.push(row);
        row = [];
        if (rows.length > 100) return undefined;
      }
    } else field += char;
  }
  if (quoted) return undefined;
  return finish(rows, row, field);
}

function finish(rows: string[][], row: string[], field: string) {
  if (row.length >= 40) return undefined;
  if (row.length || field) rows.push([...row, field]);
  return rows.length <= 100 ? rows : undefined;
}
