// Shapes the daemon's /v1 ticket API returns (see slop-bot/internal/api).
// Fields the UI does not use are left out; anything optional stays optional.

type TicketStatus =
  | "preparing"
  | "open"
  | "in_progress"
  | "discussion"
  | "misconfigured"
  | "done"
  | "cancelled";

// The lead/dev/review workflow the daemon layers on top of the ticket status.
// Both are optional: tickets filed before it, or by systems that do not set
// it, carry only `status`.
interface WorkflowPR {
  id: string;
  head?: string;
  merged_head?: string;
  merged?: boolean;
  closed?: boolean;
}

interface Workflow {
  kind?: "epic" | "task" | "deploy" | (string & {});
  role?: "lead" | "dev" | "review" | "" | (string & {});
  open_children?: string[];
  stage?:
    | "lead_intake"
    | "lead_working"
    | "dev_ready"
    | "dev_working"
    | "in_review"
    | "reviewing"
    | "changes_requested"
    | "approved"
    | "merging"
    | "done"
    | "blocked"
    | (string & {});
  epic_id?: string;
  pr?: string;
  prs?: WorkflowPR[];
}

// A ticket whose title and body belong to a GitHub issue: the daemon refuses
// edits to them (409), and the UI shows the fields as locked.
interface GithubIssue {
  repo?: string;
  number?: number;
  url?: string;
}

export interface Principal {
  kind?: "user" | "agent" | (string & {});
  agent?: string;
  ticket?: string;
  answerable?: boolean;
}

interface TicketRef {
  id?: string;
  title?: string;
  status?: string;
}

interface Review {
  repo?: string;
  url?: string;
  number?: number;
  state?: string;
  branch?: string;
  checked_at?: string;
}

export interface Comment {
  id: string;
  author?: Principal;
  body: string;
  created_at?: string;
}

interface AgentSpec {
  harness?: string;
  model?: string;
  effort?: string;
}

interface HarnessRun {
  agent?: string;
  role?: string;
  spec?: AgentSpec;
  state?: string;
  started?: string;
  ended?: string;
  moved_to?: string[];
}

export interface Ticket {
  id: string;
  title: string;
  body?: string;
  status: TicketStatus | (string & {});
  assignee?: string;
  blocked_by?: TicketRef[];
  agent?: AgentSpec;
  auto_merge?: boolean;
  urgent?: boolean;
  urgent_reason?: string;
  background?: boolean;
  created_by?: Principal;
  parent?: string;
  repos?: string[];
  // Optional on list reads; always present on GET /v1/tickets/{id}.
  comments?: Comment[];
  reviews?: Review[];
  harnesses?: HarnessRun[];
  workflow?: Workflow;
  github_issue?: GithubIssue;
  created_at?: string;
  updated_at?: string;
}

// POST /v1/tickets and PATCH /v1/tickets/{id} bodies.
export interface CreateTicketInput {
  title: string;
  body?: string;
  repos?: string[];
  assign?: boolean;
  kind?: "epic" | "task" | "deploy";
  parent?: string;
}

export interface PatchTicketInput {
  title?: string;
  body?: string;
  status?: TicketStatus | (string & {});
  with_children?: boolean;
  agent?: AgentSpec;
  auto_merge?: boolean;
  urgent?: boolean;
  urgent_reason?: string;
  background?: boolean;
  repos?: string[];
  // Edit form sends this as its own POST /v1/tickets/{id}/assign call.
  assignee?: string;
}
interface TurnStats {
  models?: string[];
  backends?: string[];
  duration_ms?: number;
  ttft_ms?: number;
  decode_rate?: number;
  prefill_rate?: number;
  prefill_ms?: number;
  decode_ms?: number;
  tokens?: number;
  prompt_tokens?: number;
  cached_tokens?: number;
  computed_tokens?: number;
  cache_hit_percent?: number;
  reasoning_tokens?: number;
  streamed?: boolean;
}

export interface TranscriptEntry {
  pos: number;
  at?: string;
  kind: "user" | "assistant" | "thinking" | "tool_call" | "tool_result" | "usage" | "turn_stats";
  text?: string;
  tool?: string;
  call_id?: string;
  is_error?: boolean;
  truncated?: number;
  usage?: {
    input: number;
    output: number;
    cache_read?: number;
    cache_write?: number;
  };
  stats?: TurnStats;
}

export interface InboxMessage {
  id: number;
  from: string;
  to: string;
  kind: string;
  body: string;
  status: string;
  created_at: string;
  ticket?: string;
  answerable?: boolean;
}

export interface AgentStatus {
  id: string;
  ticket: string;
  title?: string;
  ticket_status?: string;
  blockers?: string[];
  state: string;
  since?: string;
  harness?: string;
  model?: string;
  effort?: string;
  pool?: string;
  note?: string;
  nudges?: number;
  parked_at?: string | null;
  last_event_at?: string | null;
  last_tool?: string;
  outlives_restart?: boolean;
}

export interface Status {
  agents: AgentStatus[];
  autonomy?: boolean;
  budget?: number;
  outstanding?: number;
  // Whether the team workflow is on; an older daemon doesn't say.
  workflow?: boolean;
}


export interface ActivityEvent {
  seq: number;
  at: string;
  type: string;
  agent?: string;
  ticket?: string;
  payload?: Record<string, unknown>;
}
