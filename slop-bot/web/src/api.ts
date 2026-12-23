import type { ActivityEvent, Comment, CreateTicketInput, InboxMessage, PatchTicketInput, Status, Ticket, TranscriptEntry } from "./types";

// The daemon serves the built UI under /kanban/, where the kanban API is
// mounted at /kanban/v1/ (relative to the document). Vite dev serves the UI
// at / and proxies /v1 to the daemon or the mock server. Resolving against
// document.baseURI keeps both working.
const API_BASE = new URL("v1/", document.baseURI).toString();

const TOKEN_KEY = "slopToken";

export class ApiError extends Error {
  readonly status: number;
  // The daemon's refusal code ("ticket_waited_on"), for the UI to act on a
  // refusal without matching its text.
  readonly code?: string;

  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export function getToken(): string | null {
  try {
    return localStorage.getItem(TOKEN_KEY);
  } catch {
    return null;
  }
}

export function hasToken(): boolean {
  return Boolean(getToken());
}

export function setToken(token: string | null): void {
  try {
    if (token) localStorage.setItem(TOKEN_KEY, token);
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    // Private mode or a full quota: keep going unauthenticated.
  }
}

// Set by the app so a 401 can prompt for a token; resolves true when a token
// was saved, and the failed request is retried once with it.
type UnauthorizedHandler = () => Promise<boolean>;
let unauthorizedHandler: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

async function apiError(res: Response): Promise<ApiError> {
  let fallback = res.statusText || `HTTP ${res.status}`;
  let code: string | undefined;
  try {
    const data = (await res.json()) as { error?: unknown; message?: unknown; code?: unknown };
    if (typeof data?.error === "string" && data.error) fallback = data.error;
    else if (typeof data?.message === "string" && data.message) fallback = data.message;
    if (typeof data?.code === "string" && data.code) code = data.code;
  } catch {
    // Not JSON: keep the status text.
  }
  return new ApiError(res.status, fallback, code);
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  allowAuthRetry = true,
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;

  const res = await fetch(`${API_BASE}${path.replace(/^\/+/, "")}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });

  if (res.status === 401 && allowAuthRetry && unauthorizedHandler) {
    const saved = await unauthorizedHandler();
    if (!saved) throw new ApiError(401, "not authenticated");
    return request<T>(method, path, body, false);
  }

  if (!res.ok) throw await apiError(res);
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

async function streamRequest<T>(
  path: string,
  params: Record<string, string>,
  allowAuthRetry = true,
): Promise<T[]> {
  const headers: Record<string, string> = { Accept: "application/x-ndjson" };
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const qs = new URLSearchParams(params).toString();
  const res = await fetch(`${API_BASE}${path.replace(/^\/+/, "")}${qs ? `?${qs}` : ""}`, { headers });
  if (res.status === 401 && allowAuthRetry && unauthorizedHandler) {
    const saved = await unauthorizedHandler();
    if (!saved) throw new ApiError(401, "not authenticated");
    return streamRequest<T>(path, params, false);
  }
  if (!res.ok) throw await apiError(res);
  const text = await res.text();
  const out: T[] = [];
  for (const line of text.split("\n")) {
    const trimmed = line.trim();
    if (trimmed) out.push(JSON.parse(trimmed) as T);
  }
  return out;
}

const ticketPath = (id: string) => `/tickets/${encodeURIComponent(id)}`;

export const api = {
  listTickets: (): Promise<Ticket[]> => request<Ticket[]>("GET", "/tickets"),
  status: (): Promise<Status> => request<Status>("GET", "/status"),
  activity: (limit = 150): Promise<ActivityEvent[]> =>
    request<ActivityEvent[]>("GET", `/activity?limit=${encodeURIComponent(String(limit))}`),
  getTicket: (id: string): Promise<Ticket> => request<Ticket>("GET", ticketPath(id)),
  createTicket: (input: CreateTicketInput): Promise<Ticket> =>
    request<Ticket>("POST", "/tickets", input),
  patchTicket: (id: string, patch: PatchTicketInput): Promise<Ticket> =>
    request<Ticket>("PATCH", ticketPath(id), patch),
  // The answer's note is what the user should know of the delete: that a
  // GitHub issue stays where only slop-bot's copy went.
  deleteTicket: (id: string): Promise<{ note?: string } | undefined> =>
    request<{ note?: string } | undefined>("DELETE", ticketPath(id)),
  assignTicket: (id: string, assignee: string): Promise<Ticket> =>
    request<Ticket>("POST", `${ticketPath(id)}/assign`, { assignee }),
  addComment: (id: string, body: string): Promise<Comment> =>
    request<Comment>("POST", `${ticketPath(id)}/comments`, { body }),
  decideTicket: (id: string, action: "approve" | "request-changes", comment: string): Promise<Ticket> =>
    request<Ticket>("POST", `${ticketPath(id)}/decision`, { action, comment }),
  uploadAttachment: (input: { filename: string; content_type: string; data: string }): Promise<{
    id: string;
    url: string;
    name: string;
    content_type: string;
    size: number;
  }> => request("POST", "/attachments", input),
  inbox: (): Promise<InboxMessage[]> => request<InboxMessage[]>("GET", "/inbox"),
  inboxLog: (): Promise<InboxMessage[]> =>
    request<InboxMessage[]>("GET", "/inbox/log?target=user"),
  tell: (to: string, text: string): Promise<{ recipients: number }> =>
    request<{ recipients: number }>("POST", "/tell", { to, text }),
  ackInbox: (ids: number[]): Promise<{ read: number }> =>
    request<{ read: number }>("POST", "/inbox/ack", { ids }),
  transcript: (
    id: string,
    opts: { after?: number; before?: number; tail?: number; full?: boolean } = {},
  ): Promise<TranscriptEntry[]> => {
    const params: Record<string, string> = {};
    if (opts.after !== undefined) params.after = String(opts.after);
    if (opts.before !== undefined) params.before = String(opts.before);
    if (opts.tail !== undefined) params.tail = String(opts.tail);
    if (opts.full) params.full = "1";
    return streamRequest<TranscriptEntry>(`/transcript/${encodeURIComponent(id)}`, params);
  },
};