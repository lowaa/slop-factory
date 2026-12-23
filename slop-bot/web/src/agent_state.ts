import { humanize } from "./columns";

/**
 * Agent state is the internal FSM leaf. `waiting_merge` is also what
 * `slop-bot wait` parks on, so a lead waiting between child sweeps shows
 * waiting_merge while its ticket is still in progress: name the ticket's
 * workflow context rather than calling every parked agent "Waiting Merge".
 */
export function agentStateLabel(state: string, stage?: string, parked = false): string {
  if (state === "waiting_merge") {
    if (stage === "in_review" || stage === "reviewing") return "Waiting for review";
    if (stage === "approved" || stage === "merging") return "Waiting to merge";
    return "Waiting";
  }
  return parked ? `${humanize(state)} (parked)` : humanize(state);
}
