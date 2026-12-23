// Zero-dependency mock of the slop-bot daemon's /v1 ticket API, for local UI
// development (see ../README.md). Everything lives in memory; restarting the
// server or POSTing /reset restores the sample tickets.
//
//   node mock/server.mjs            # 127.0.0.1:8787
//   PORT=9000 node mock/server.mjs  # another port
//   SLOP_MOCK_TOKEN=*** node ...  # require "Authorization: Bearer <token>"
//
// The UI in dev proxies /v1 here (VITE_API_PROXY overrides the target).

import http from "node:http";
import { sampleTickets } from "./sample_tickets.mjs";

const HOST = process.env.MOCK_HOST || "127.0.0.1";
const PORT = Number(process.env.PORT || process.env.MOCK_PORT || 8787);
const TOKEN = process.env.SLOP_MOCK_TOKEN || "";
const MAX_BODY = 1024 * 1024;

const STATUSES = [
  "preparing",
  "open",
  "in_progress",
  "discussion",
  "misconfigured",
  "done",
  "cancelled",
];

const state = {
  tickets: [],
  nextTicketId: 1,
  nextCommentId: 1,
};

function reseed() {
  state.tickets = sampleTickets();
  state.nextTicketId = Math.max(0, ...state.tickets.map((t) => Number(t.id) || 0)) + 1;
  const commentIds = state.tickets.flatMap((t) =>
    (t.comments || []).map((c) => Number(String(c.id).replace(/^c/, "")) || 0),
  );
  state.nextCommentId = Math.max(0, ...commentIds) + 1;
}
reseed();

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

function sendJSON(res, status, body) {
  const data = body === undefined ? "" : JSON.stringify(body, null, 2);
  const headers = { "Content-Type": "application/json; charset=utf-8" };
  if (data) headers["Content-Length"] = Buffer.byteLength(data);
  res.writeHead(status, headers);
  res.end(data);
}

function findTicket(id) {
  const ticket = state.tickets.find((t) => t.id === id);
  if (!ticket) throw new HttpError(404, `no ticket ${id}`);
  return ticket;
}

// Reads carry comments and reviews; harnesses are detail-only.
function publicTicket(ticket, { detail = false } = {}) {
  const out = { ...ticket };
  if (!detail) delete out.harnesses;
  out.comments = out.comments || [];
  out.reviews = out.reviews || [];
  return out;
}

function requireNonEmptyString(value, field) {
  if (typeof value !== "string" || value.trim() === "") {
    throw new HttpError(400, `${field} is required`);
  }
  return value;
}

function reposOf(body) {
  if (body.repos === undefined) return undefined;
  if (!Array.isArray(body.repos) || body.repos.some((r) => typeof r !== "string")) {
    throw new HttpError(400, "repos must be an array of strings");
  }
  return body.repos.map((r) => r.trim()).filter(Boolean);
}

function createTicket(body) {
  const title = requireNonEmptyString(body.title, "title");
  const kind = body.kind === "epic" || body.kind === "deploy" ? body.kind : "task";
  const parent = typeof body.parent === "string" && body.parent.trim() ? body.parent.trim() : "";
  const repos = reposOf(body);
  const now = new Date().toISOString();
  const ticket = {
    id: String(state.nextTicketId++),
    title,
    body: typeof body.body === "string" ? body.body : "",
    status: STATUSES.includes(body.status) ? body.status : "preparing",
    workflow: {
      kind,
      role: kind === "epic" ? "lead" : "",
      stage: kind === "epic" ? "lead_intake" : "dev_ready",
      ...(parent ? { epic_id: parent } : {}),
    },
    ...(parent ? { parent } : {}),
    ...(body.assign ? { assignee: "maintainer" } : {}),
    agent: {},
    auto_merge: Boolean(body.auto_merge),
    urgent: Boolean(body.urgent),
    ...(typeof body.urgent_reason === "string" && body.urgent_reason
      ? { urgent_reason: body.urgent_reason }
      : {}),
    background: Boolean(body.background),
    created_by: { kind: "user" },
    ...(repos && repos.length ? { repos } : {}),
    comments: [],
    reviews: [],
    harnesses: [],
    created_at: now,
    updated_at: now,
  };
  state.tickets.push(ticket);
  return { status: 201, body: publicTicket(ticket) };
}

function patchTicket(id, body) {
  const ticket = findTicket(id);
  // A linked GitHub issue owns the title and body: answer 409 rather than
  // silently diverging from the issue.
  if (ticket.github_issue) {
    const titleChanged = body.title !== undefined && body.title !== ticket.title;
    const bodyChanged = body.body !== undefined && body.body !== ticket.body;
    if (titleChanged || bodyChanged) {
      throw new HttpError(
        409,
        `title and body are locked by the linked GitHub issue #${ticket.github_issue.number}`,
      );
    }
  }
  if (body.title !== undefined) ticket.title = requireNonEmptyString(body.title, "title");
  if (body.body !== undefined) {
    if (typeof body.body !== "string") throw new HttpError(400, "body must be a string");
    ticket.body = body.body;
  }
  if (body.status !== undefined) {
    if (!STATUSES.includes(body.status)) {
      throw new HttpError(400, `status must be one of: ${STATUSES.join(", ")}`);
    }
    ticket.status = body.status;
  }
  if (body.repos !== undefined) {
    const repos = reposOf(body);
    if (repos === undefined) throw new HttpError(400, "repos must be an array of strings");
    if (repos.length) ticket.repos = repos;
    else delete ticket.repos;
  }
  for (const field of ["auto_merge", "urgent", "background"]) {
    if (body[field] !== undefined) ticket[field] = Boolean(body[field]);
  }
  if (body.urgent_reason !== undefined) {
    if (body.urgent_reason) ticket.urgent_reason = String(body.urgent_reason);
    else delete ticket.urgent_reason;
  }
  ticket.updated_at = new Date().toISOString();
  return { status: 200, body: publicTicket(ticket) };
}

function assignTicket(id, body) {
  const ticket = findTicket(id);
  const raw = typeof body.assignee === "string" ? body.assignee.trim() : "";
  if (raw === "") delete ticket.assignee;
  else ticket.assignee = raw === "me" ? "maintainer" : raw;
  ticket.updated_at = new Date().toISOString();
  return { status: 200, body: publicTicket(ticket) };
}

function deleteTicket(id) {
  const ticket = findTicket(id);
  state.tickets = state.tickets.filter((t) => t !== ticket);
  return { status: 204 };
}

function addComment(id, body) {
  const ticket = findTicket(id);
  const comment = {
    id: `c${state.nextCommentId++}`,
    author: { kind: "user" },
    body: requireNonEmptyString(body.body, "body"),
    created_at: new Date().toISOString(),
  };
  ticket.comments = [...(ticket.comments || []), comment];
  ticket.updated_at = comment.created_at;
  return { status: 201, body: comment };
}

function decideTicket(id, body) {
  const ticket = findTicket(id);
  const action = body.action;
  if (action !== "approve" && action !== "request-changes") {
    throw new HttpError(400, "action must be approve or request-changes");
  }
  ticket.workflow = {
    ...ticket.workflow,
    stage: action === "approve" ? "approved" : "changes_requested",
    role: ticket.workflow?.kind === "epic" ? "lead" : action === "approve" ? "" : "dev",
  };
  if (typeof body.comment === "string" && body.comment.trim()) {
    ticket.comments = [
      ...(ticket.comments || []),
      {
        id: `c${state.nextCommentId++}`,
        author: { kind: "user" },
        body: body.comment,
        created_at: new Date().toISOString(),
      },
    ];
  }
  ticket.updated_at = new Date().toISOString();
  return { status: 200, body: publicTicket(ticket) };
}

function listTickets(query) {
  let tickets = state.tickets;
  const statusFilter = (query.get("status") || "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  if (statusFilter.length) tickets = tickets.filter((t) => statusFilter.includes(t.status));
  const assignee = query.get("assignee");
  if (assignee && assignee !== "me") tickets = tickets.filter((t) => t.assignee === assignee);
  return { status: 200, body: tickets.map((t) => publicTicket(t)) };
}

// Each route: method, a pattern with named groups, and the handler. Handlers
// return {status, body} or throw HttpError.
const routes = [
  {
    method: "GET",
    pattern: /^\/v1\/health$/,
    handle: () => ({
      status: 200,
      body: {
        version: "mock",
        api_version: 0,
        pid: process.pid,
        started_at: new Date().toISOString(),
        socket: "mock",
      },
    }),
  },
  {
    method: "GET",
    pattern: /^\/v1\/status$/,
    handle: () => ({ status: 200, body: { agents: [], autonomy: true, budget: 170, outstanding: 0, workflow: true } }),
  },
  {
    method: "GET",
    pattern: /^\/v1\/activity$/,
    handle: () => ({ status: 200, body: [] }),
  },
  { method: "GET", pattern: /^\/v1\/tickets$/, handle: (ctx) => listTickets(ctx.query) },
  { method: "POST", pattern: /^\/v1\/tickets$/, handle: (ctx) => createTicket(ctx.body) },
  {
    method: "GET",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)$/,
    handle: (ctx) => ({ status: 200, body: publicTicket(findTicket(ctx.params.id), { detail: true }) }),
  },
  {
    method: "PATCH",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)$/,
    handle: (ctx) => patchTicket(ctx.params.id, ctx.body),
  },
  {
    method: "DELETE",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)$/,
    handle: (ctx) => deleteTicket(ctx.params.id),
  },
  {
    method: "POST",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)\/assign$/,
    handle: (ctx) => assignTicket(ctx.params.id, ctx.body),
  },
  {
    method: "POST",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)\/decision$/,
    handle: (ctx) => decideTicket(ctx.params.id, ctx.body),
  },
  {
    method: "POST",
    pattern: /^\/v1\/tickets\/(?<id>[^/]+)\/comments$/,
    handle: (ctx) => addComment(ctx.params.id, ctx.body),
  },
  // Mock-only, not part of the daemon's API: restore the sample tickets.
  {
    method: "POST",
    pattern: /^\/reset$/,
    handle: () => {
      reseed();
      return { status: 200, body: { ok: true, tickets: state.tickets.length } };
    },
  },
];

async function readJSON(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) throw new HttpError(413, "body too large");
    chunks.push(chunk);
  }
  if (!chunks.length) return {};
  try {
    const parsed = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("not an object");
    }
    return parsed;
  } catch {
    throw new HttpError(400, "body must be a JSON object");
  }
}

const hintPage = `<!doctype html>
<meta charset="utf-8">
<title>slop-bot mock API</title>
<style>body{font:16px/1.5 system-ui,sans-serif;margin:3rem auto;max-width:42rem;color:#222;padding:0 1rem}code{background:#f2f2f2;padding:.1rem .3rem;border-radius:3px}</style>
<h1>slop-bot mock API</h1>
<p>This is the mock of the daemon's <code>/v1</code> ticket API. The kanban UI is served by Vite on port 5173 (<code>npm run dev</code> in <code>slop-bot/web</code>).</p>
<p>Try <code>GET /v1/tickets</code>, or restore the sample tickets with <code>curl -X POST http://localhost:${PORT}/reset</code>.</p>
`;

const server = http.createServer(async (req, res) => {
  res.setHeader("Access-Control-Allow-Origin", "*");
  res.setHeader("Access-Control-Allow-Headers", "Authorization, Content-Type");
  res.setHeader("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS");
  res.on("finish", () => {
    console.log(`${new Date().toISOString()} ${req.method} ${req.url} -> ${res.statusCode}`);
  });
  if (req.method === "OPTIONS") {
    res.writeHead(204);
    res.end();
    return;
  }

  let url;
  try {
    url = new URL(req.url, `http://${req.headers.host || `localhost:${PORT}`}`);
  } catch {
    sendJSON(res, 400, { error: "malformed URL" });
    return;
  }
  const path = url.pathname.replace(/\/+$/, "") || "/";

  try {
    if (TOKEN && path !== "/v1/health") {
      const header = req.headers.authorization || "";
      if (header !== `Bearer ${TOKEN}`) throw new HttpError(401, "unauthorized");
    }

    if (req.method === "GET" && path === "/") {
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      res.end(hintPage);
      return;
    }

    let matched = null;
    for (const route of routes) {
      if (route.method !== req.method) continue;
      const m = route.pattern.exec(path);
      if (m) {
        matched = { route, params: m.groups || {} };
        break;
      }
    }
    if (!matched) throw new HttpError(404, `no route for ${req.method} ${path}`);

    const body = req.method === "GET" || req.method === "DELETE" ? {} : await readJSON(req);
    const { status, body: responseBody } = matched.route.handle({
      params: matched.params,
      body,
      query: url.searchParams,
    });
    sendJSON(res, status, responseBody);
  } catch (error) {
    if (error instanceof HttpError) {
      sendJSON(res, error.status, { error: error.message });
      return;
    }
    console.error(error);
    sendJSON(res, 500, { error: "mock server error" });
  }
});

server.listen(PORT, HOST, () => {
  console.log(
    `slop-bot mock API on http://${HOST}:${PORT} (${state.tickets.length} sample tickets)`,
  );
  if (TOKEN) console.log("auth on: requests need Authorization: Bearer $SLOP_MOCK_TOKEN");
});