import type { Ticket } from "./types";

// The board's columns, in flow order. A ticket sits in the first column whose
// stages contain its workflow stage; `stages` also holds the legacy ticket
// statuses that stand in for a stage.

export interface ColumnDef {
  id: string;
  title: string;
  stages: readonly string[];
}

export const COLUMNS: readonly ColumnDef[] = [
  {
    id: "backlog",
    title: "Backlog / Ready",
    stages: ["lead_intake", "dev_ready", "preparing", "open"],
  },
  { id: "in_progress", title: "In Progress", stages: ["lead_working", "dev_working", "in_progress"] },
  { id: "in_review", title: "In Review", stages: ["in_review", "reviewing"] },
  // A discussion waits on a person's decision, like review feedback does.
  { id: "changes_requested", title: "Changes Requested", stages: ["changes_requested", "discussion"] },
  { id: "approved", title: "Approved", stages: ["approved", "merging"] },
  { id: "done", title: "Done", stages: ["done", "cancelled"] },
];

// Tickets filed before the workflow object, or by systems that do not set it,
// carry only `status`: map the statuses that mean the same thing onto stages.
const STATUS_STAGES: Readonly<Record<string, string>> = {
  preparing: "dev_ready",
  open: "dev_ready",
  // Parked until its spec is fixed: not flowing, so it waits in the backlog.
  misconfigured: "dev_ready",
  in_progress: "dev_working",
  discussion: "changes_requested",
  done: "done",
  cancelled: "done",
};

// Nothing is approved on the board without the team workflow: a ticket goes
// from its open PR to done.
export function columnsFor(workflowOn: boolean): readonly ColumnDef[] {
  return workflowOn ? COLUMNS : COLUMNS.filter((c) => c.id !== "approved");
}

const columnWith = (stage: string) => COLUMNS.find((c) => c.stages.includes(stage));

export function columnOf(ticket: Ticket, workflowOn: boolean): ColumnDef {
  // A stage with no column of its own (blocked) falls back to the status.
  const staged = workflowOn && ticket.workflow?.stage ? columnWith(ticket.workflow.stage) : undefined;
  if (staged) return staged;
  const stage = !workflowOn && inReview(ticket) ? "in_review" : (STATUS_STAGES[ticket.status] ?? "unknown");
  return columnWith(stage) ?? COLUMNS[0];
}

// Without the workflow, an open PR is what says a ticket is in review. One in
// discussion waits on a person first, PR or not.
function inReview(ticket: Ticket): boolean {
  if (["done", "cancelled", "discussion"].includes(ticket.status)) return false;
  return (ticket.reviews ?? []).some((r) => r.state === "open");
}

export function isBlocked(ticket: Ticket): boolean {
  return Boolean(ticket.blocked_by?.length) || ticket.workflow?.stage === "blocked";
}

// Tickets grouped per column, in the order COLUMNS declares them.
export function groupByColumn(tickets: readonly Ticket[], workflowOn: boolean): Map<string, Ticket[]> {
  const groups = new Map<string, Ticket[]>(COLUMNS.map((c) => [c.id, []]));
  for (const ticket of tickets) {
    groups.get(columnOf(ticket, workflowOn).id)?.push(ticket);
  }
  return groups;
}

// "dev_ready" -> "Dev ready", for stages and roles the API sends us.
export function humanize(value: string): string {
  const words = value.replace(/[_-]+/g, " ").split(" ").filter(Boolean);
  return words.map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
}
