import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";

// The daemon decides what needs attention, so the page and `slop-bot status`
// can't disagree. An older daemon sends none.
export function attentionCount(data: Snapshot) {
  return Number(data.attention?.count ?? 0n);
}

export function unreadCount(data: Snapshot) {
  return Number(data.attention?.unreadCount ?? 0n);
}
