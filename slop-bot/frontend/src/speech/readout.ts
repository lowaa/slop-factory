import type { Chat } from "../../../webapi/gen/slopbot/web/v1/chat_pb";
import type { GetDashboardResponse } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import { attentionCount } from "../attention_items";
import type { Decision } from "../decision_context";

// Drop whole lines. Removing just a marker can turn a credential or command
// into ordinary prose, especially when an assistant quotes tool output.
const sensitive = /password|passwd|passphrase|secret|token|bearer|authorization|cookie|api[ _-]?key|private[ _-]?key|credential|access[ _-]?key|\b(?:sk-|gh\w_|github_pat_|AKIA|eyJ)|[\w+/-]{24,}|:\/\//i;
const technical = /^(?:\s{4}|\t)|^\s*(?:[$>{[]|tool\b|tool_|running command|command:|output:|diff |@@|import |export |const |let |func |def |class |npm |git |go test )|[`{}<>;=]|\w+\(.*\)/i;

export function prose(text: string, full = true) {
  const lines: string[] = [];
  let fence = "";
  for (const line of text.split(/\r?\n/)) {
    const marker = line.match(/^\s*(`{3,}|~{3,})/)?.[1];
    if (fence) {
      if (marker?.startsWith(fence)) fence = "";
      continue;
    }
    if (marker) fence = marker;
    else if (sensitive.test(line)) {
      // Values may be on the next line or span a private key block.
      if (/[:=]\s*$|BEGIN .*PRIVATE KEY/i.test(line)) break;
    } else if (line.trim() && !technical.test(line)) lines.push(line.trim());
  }
  const safe = lines.join(" ");
  return full ? safe : firstSentence(safe);
}

function firstSentence(safe: string) {
  const first = safe.match(/^.*?[.!?](?=\s|$)/)?.[0] ?? safe;
  return first.length <= 240 ? first : first.slice(0, 237) + "…";
}

export function decisionText({ q, ticket }: Decision) {
  const fields = [q.question, ...q.options, q.recommend];
  const target = `Ticket ${ticket.id}, question ${q.id}.`;
  if (fields.some(value => prose(value) !== value)) return target + " Review the details on screen.";
  const options = q.options.length ? " Options. " + q.options.join(". ") + "." : "";
  return target + " " + q.question + options + (q.recommend ? " Recommended. " + q.recommend : "");
}

export function chatTarget(chat: Chat) {
  const { kind, target } = chat.scope!;
  return [kind, target, "chat", chat.id].filter(Boolean).join(" ");
}

export function attentionText(count: number) {
  return count === 1 ? "1 item needs attention" : `${count} items need attention`;
}

export function statusText(chat: Chat, data: GetDashboardResponse) {
  const { kind, target } = chat.scope!;
  const tickets = data.queue.filter(t => kind === "global" || (kind === "ticket" ? t.id === target : t.repos.includes(target)));
  const total = tickets.length === 1 ? "1 ticket" : tickets.length + " tickets";
  const work = kind === "ticket" ? tickets[0]?.status ?? "Outside the queue" : total + " in scope";
  const name = prose(chatTarget(chat)) || "Chat " + chat.id;
  return `${name}. ${chat.live ? "Working" : "Idle"}. ${work}. ${attentionText(attentionCount(data))} overall.`;
}

export function command(text: string, kind: "message" | "answer") {
  const phrase = text.trim().replace(/[.!?]+$/, "").toLowerCase();
  if (phrase === "stop" || phrase === "cancel") return { stop: true };
  if (phrase === "status" || phrase === "read reply" || phrase === "read decision") return { read: phrase } as const;
  if (phrase.startsWith(kind + " ")) {
    const draft = text.trim().slice(kind.length).trim();
    if (!/^(?:[a-z]|hey|yes|no|confirm|cancel|stop)[.!?]*$/i.test(draft)) return { draft };
  }
  return {};
}
