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

export function stageOf(ticket: Ticket): string {
  const stage = ticket.workflow?.stage;
  if (stage) return stage;
  return STATUS_STAGES[ticket.status] ?? "unknown";
}

export function columnOf(ticket: Ticket): ColumnDef {
  const stage = ticket.workflow?.stage;
  if (stage) {
    const column = COLUMNS.find((c) => c.stages.includes(stage));
    // A stage with no column of its own (blocked) falls back to the status.
    if (column) return column;
  }
  return columnForStatus(ticket.status);
}

function columnForStatus(status: string): ColumnDef {
  const stage = STATUS_STAGES[status] ?? "unknown";
  return COLUMNS.find((c) => c.stages.includes(stage)) ?? COLUMNS[0];
}

export function isBlocked(ticket: Ticket): boolean {
  return Boolean(ticket.blocked_by?.length) || ticket.workflow?.stage === "blocked";
}

// Tickets grouped per column, in the order COLUMNS declares them.
export function groupByColumn(tickets: readonly Ticket[]): Map<string, Ticket[]> {
  const groups = new Map<string, Ticket[]>(COLUMNS.map((c) => [c.id, []]));
  for (const ticket of tickets) {
    groups.get(columnOf(ticket).id)?.push(ticket);
  }
  return groups;
}

// "dev_ready" -> "Dev ready", for stages and roles the API sends us.
export function humanize(value: string): string {
  const words = value.replace(/[_-]+/g, " ").split(" ").filter(Boolean);
  return words.map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
}