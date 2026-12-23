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
// was saved, and the failed request is retried once with it. `background` is
// true for reads, which polling makes without the user asking.
type UnauthorizedHandler = (background: boolean) => Promise<boolean>;
let unauthorizedHandler: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

function apiError(answer: Answer): ApiError {
  let message = answer.statusText || `HTTP ${answer.status}`;
  let code: string | undefined;
  try {
    const data: { error?: unknown; message?: unknown; code?: unknown } | null = JSON.parse(answer.text);
    if (typeof data?.error === "string" && data.error) message = data.error;
    else if (typeof data?.message === "string" && data.message) message = data.message;
    if (typeof data?.code === "string" && data.code) code = data.code;
  } catch {
    // Not JSON: the status text will do.
  }
  return new ApiError(answer.status, message, code);
}

// The daemon gives an ordinary request 15 seconds to be answered.
const TIMEOUT_MS = 20_000;
// And an image five minutes, for a slow phone.
const UPLOAD_TIMEOUT_MS = 5 * 60_000;

interface Call {
  method: string;
  path: string;
  accept?: string;
  body?: unknown;
  timeoutMs?: number;
}

interface Answer {
  status: number;
  ok: boolean;
  statusText: string;
  text: string;
}

function headersFor(call: Call): Record<string, string> {
  const headers: Record<string, string> = { Accept: call.accept ?? "application/json" };
  if (call.body !== undefined) headers["Content-Type"] = "application/json";
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  return headers;
}

// One request and its whole answer, or an error once its time is up: a
// request that hangs would otherwise hold up whatever waits for it for good.
async function exchange(call: Call): Promise<Answer> {
  const abort = new AbortController();
  const timer = window.setTimeout(() => abort.abort(), call.timeoutMs ?? TIMEOUT_MS);
  try {
    const res = await fetch(`${API_BASE}${call.path.replace(/^\/+/, "")}`, {
      method: call.method,
      headers: headersFor(call),
      body: call.body === undefined ? undefined : JSON.stringify(call.body),
      signal: abort.signal,
    });
    return { status: res.status, ok: res.ok, statusText: res.statusText, text: await res.text() };
  } catch (error) {
    if (!abort.signal.aborted) throw error;
    const outcome = call.method === "GET" ? "" : " It may still have gone through.";
    throw new ApiError(0, `The daemon didn't answer in time.${outcome}`);
  } finally {
    window.clearTimeout(timer);
  }
}

async function send(call: Call): Promise<string> {
  let answer = await exchange(call);
  if (answer.status === 401 && unauthorizedHandler) {
    if (!(await unauthorizedHandler(call.method === "GET"))) throw new ApiError(401, "not authenticated");
    answer = await exchange(call);
  }
  if (!answer.ok) throw apiError(answer);
  return answer.text;
}

async function request<T>(method: string, path: string, body?: unknown, timeoutMs?: number): Promise<T> {
  const text = await send({ method, path, body, timeoutMs });
  const answer: T = text ? JSON.parse(text) : undefined;
  return answer;
}

async function streamRequest<T>(path: string, params: Record<string, string>): Promise<T[]> {
  const query = new URLSearchParams(params).toString();
  const text = await send({ method: "GET", path: `${path}${query ? `?${query}` : ""}`, accept: "application/x-ndjson" });
  return text
    .split("\n")
    .filter((line) => line.trim())
    .map((line): T => JSON.parse(line));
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
  decideTicket: (id: string, action: "approve" | "request-changes", comment: string, reviewed?: Record<string, string>): Promise<Ticket> =>
    request<Ticket>("POST", `${ticketPath(id)}/decision`, { action, comment, reviewed }),
  uploadAttachment: (input: { filename: string; content_type: string; data: string; ticket?: string }): Promise<{
    id: string;
    url: string;
    name: string;
    content_type: string;
    size: number;
  }> => request("POST", "/attachments", input, UPLOAD_TIMEOUT_MS),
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
