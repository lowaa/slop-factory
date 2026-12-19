import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";

export function merges(data: Snapshot) {
  return data.agents.filter(a => a.state === "waiting_merge" && !a.mergeGranted && data.queue.some(t =>
    t.id === a.ticket && !t.autoMerge && t.status !== "discussion"));
}

export function attentionCount(data: Snapshot) {
  return data.questions.length + data.unread.length + merges(data).length
    + data.queue.filter(t => t.status === "discussion").length;
}
