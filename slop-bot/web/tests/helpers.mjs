// In-page mock of the daemon's /v1 ticket API for browser tests. It mirrors
// mock/server.mjs closely enough to exercise the UI over realistic responses,
// and records every request so tests can assert on what the UI sent.

export const REPO = "lowaa/slop-factory";

const ISO = "2026-01-01T00:00:00.000Z";

export function ticket(overrides = {}) {
  return {
    id: "1",
    title: "Ticket",
    body: "",
    status: "open",
    agent: {},
    auto_merge: false,
    urgent: false,
    background: false,
    created_by: { kind: "user" },
    repos: [REPO],
    comments: [],
    reviews: [],
    created_at: ISO,
    updated_at: ISO,
    ...overrides,
  };
}

export function comment(id, author, body, created_at = ISO) {
  return { id, author, body, created_at };
}

function clone(value) {
  return JSON.parse(JSON.stringify(value));
}

const applyPatch = (t, body) => {
  if (body.urgent_reason && body.urgent === undefined) {
    throw new HttpProblem(400, "an urgent reason needs urgent set with it");
  }
  if (t.github_issue) {
    const titleChanged = body.title !== undefined && body.title !== t.title;
    const bodyChanged = body.body !== undefined && body.body !== t.body;
    if (titleChanged || bodyChanged) {
      throw new HttpProblem(
        409,
        `title and body are locked by the linked GitHub issue #${t.github_issue.number}`,
      );
    }
  }
  for (const field of ["title", "body", "status", "auto_merge", "urgent", "background", "urgent_reason"]) {
    if (body[field] !== undefined) t[field] = body[field];
  }
  if (body.repos !== undefined) {
    if (body.repos.length) t.repos = body.repos;
    else delete t.repos;
  }
  t.updated_at = new Date().toISOString();
};

export function mockApi(initialTickets, options = {}) {
  const state = {
    tickets: clone(initialTickets),
    nextTicketId: Math.max(0, ...initialTickets.map((t) => Number(t.id) || 0)) + 1,
    nextCommentId: 1,
    requests: [],
    transcripts: clone(options.transcripts || {}),
    inbox: clone(options.inbox || []),
    endedPeers: new Set(options.endedPeers || []),
    agents: clone(options.agents || []),
    activity: clone(options.activity || []),
    // By ticket id: the daemon's refusal of its delete ({ status, code,
    // error }), or the note its delete answers with.
    deleteRefusals: clone(options.deleteRefusals || {}),
    deleteNotes: clone(options.deleteNotes || {}),
    workflow: options.workflow ?? true,
    nextImage: 1,
    held: [],
  };
  const token = options.token || null;

  const record = (request, body) => {
    const url = new URL(request.url());
    state.requests.push({
      method: request.method(),
      path: url.pathname,
      query: url.search,
      body,
      authorization: request.headers()["authorization"] || null,
    });
  };

  const count = (method, pathPrefix) =>
    state.requests.filter((r) => r.method === method && r.path.startsWith(pathPrefix)).length;

  const last = (method, pathPrefix) =>
    state.requests.toReversed().find((r) => r.method === method && r.path.startsWith(pathPrefix));

  const find = (id) => {
    const found = state.tickets.find((t) => t.id === id);
    if (!found) throw new HttpProblem(404, `no ticket ${id}`);
    return found;
  };

  const publicTicket = (t, detail = false) => {
    const out = clone(t);
    if (!detail) delete out.harnesses;
    out.comments = out.comments || [];
    out.reviews = out.reviews || [];
    return out;
  };

  async function handle(route, request) {
    const url = new URL(request.url());
    const path = url.pathname;
    const method = request.method();
    let body;
    if (method === "POST" || method === "PATCH") {
      try {
        body = request.postDataJSON();
      } catch {
        body = undefined;
      }
    }
    record(request, body);
    const held = state.held.find((one) => one.method === method && path.startsWith(one.prefix));
    if (held) {
      held.arrived();
      await held.released;
    }

    if (token && path !== "/v1/health" && request.headers()["authorization"] !== `Bearer ${token}`) {
      return route.fulfill({
        status: 401,
        contentType: "application/json",
        body: JSON.stringify({ error: "unauthorized" }),
      });
    }

    try {
      const respond = (status, payload) =>
        route.fulfill({
          status,
          contentType: "application/json",
          body: payload === undefined ? "" : JSON.stringify(payload),
        });

      if (method === "GET" && path === "/v1/tickets") {
        return respond(200, state.tickets.map((t) => publicTicket(t)));
      }
      if (method === "GET" && path === "/v1/status") {
        return respond(200, { agents: clone(state.agents), autonomy: true, budget: 170, outstanding: 0, workflow: state.workflow });
      }
      if (method === "GET" && path === "/v1/activity") {
        return respond(200, clone(state.activity));
      }
      if (method === "POST" && path === "/v1/tickets") {
        const now = new Date().toISOString();
        const kind = body.kind === "epic" ? "epic" : "task";
        const created = {
          id: String(state.nextTicketId++),
          title: body.title,
          body: body.body ?? "",
          status: "preparing",
          workflow: {
            kind,
            role: kind === "epic" ? "lead" : "",
            stage: kind === "epic" ? "lead_intake" : "dev_ready",
            ...(body.parent ? { epic_id: String(body.parent) } : {}),
          },
          ...(body.parent ? { parent: body.parent } : {}),
          ...(body.assign ? { assignee: "maintainer" } : {}),
          agent: {},
          auto_merge: false,
          urgent: false,
          background: false,
          created_by: { kind: "user" },
          ...(body.repos && body.repos.length ? { repos: body.repos } : {}),
          comments: [],
          reviews: [],
          created_at: now,
          updated_at: now,
        };
        state.tickets.push(created);
        return respond(201, publicTicket(created));
      }
      let match;
      if ((match = /^\/v1\/tickets\/([^/]+)$/.exec(path))) {
        const id = decodeURIComponent(match[1]);
        if (method === "GET") return respond(200, publicTicket(find(id), true));
        if (method === "PATCH") {
          const target = find(id);
          applyPatch(target, body || {});
          return respond(200, publicTicket(target));
        }
        if (method === "DELETE") {
          find(id);
          const refusal = state.deleteRefusals[id];
          if (refusal) return respond(refusal.status, { code: refusal.code, error: refusal.error });
          state.tickets = state.tickets.filter((t) => t.id !== id);
          const note = state.deleteNotes[id];
          return note ? respond(200, { note }) : respond(204);
        }
      }
      if ((match = /^\/v1\/tickets\/([^/]+)\/assign$/.exec(path)) && method === "POST") {
        const target = find(decodeURIComponent(match[1]));
        const raw = body && typeof body.assignee === "string" ? body.assignee.trim() : "";
        if (raw === "") delete target.assignee;
        else target.assignee = raw === "me" ? "maintainer" : raw;
        target.updated_at = new Date().toISOString();
        return respond(200, publicTicket(target));
      }
      if (path === "/v1/attachments" && method === "POST") {
        const bodyJSON = body || {};
        const name = String(bodyJSON.filename || "image");
        const contentType = String(bodyJSON.content_type || "image/png");
        const id = `a1b2c3d4e5f6071${7 + state.nextImage++}.png`;
        return respond(200, {
          id,
          url: `/v1/attachments/${id}`,
          name,
          content_type: contentType,
          size: 4,
        });
      }
      if (path === "/v1/tell" && method === "POST") {
        if (state.endedPeers.has(String(body?.to || ""))) {
          return respond(404, { error: `agents: no such agent, ticket with a live agent, or user: "${body?.to}"` });
        }
        const nextId = Math.max(0, ...state.inbox.map((m) => m.id)) + 1;
        state.inbox.push({
          id: nextId,
          from: "user",
          to: String(body?.to || ""),
          kind: "tell",
          body: String(body?.text || ""),
          status: "read",
          created_at: new Date().toISOString(),
          answerable: true,
        });
        return respond(200, { recipients: 1 });
      }
      if (path === "/v1/inbox" && method === "GET") {
        return respond(200, clone(state.inbox.filter((m) => m.status !== "read")));
      }
      if (path === "/v1/inbox/log" && method === "GET") {
        return respond(200, clone(state.inbox));
      }
      if (path === "/v1/inbox/ack" && method === "POST") {
        const ids = new Set(Array.isArray(body?.ids) ? body.ids : []);
        let read = 0;
        for (const message of state.inbox) {
          if (ids.has(message.id)) {
            message.status = "read";
            read++;
          }
        }
        return respond(200, { read });
      }
      if ((match = /^\/v1\/transcript\/([^/]+)$/.exec(path)) && method === "GET") {
        const id = decodeURIComponent(match[1]);
        let entries = clone(state.transcripts[id] || []);
        if (url.searchParams.has("after")) {
          const after = Number(url.searchParams.get("after")) || 0;
          entries = entries.filter((e) => e.pos > after);
        }
        if (url.searchParams.has("before")) {
          const before = Number(url.searchParams.get("before")) || 0;
          entries = entries.filter((e) => e.pos < before);
        }
        const tail = Number(url.searchParams.get("tail")) || 0;
        if (tail > 0 && entries.length > tail) entries = entries.slice(-tail);
        return route.fulfill({
          status: 200,
          contentType: "application/x-ndjson",
          body: entries.map((e) => JSON.stringify(e)).join("\n") + (entries.length ? "\n" : ""),
        });
      }
      if ((match = /^\/v1\/tickets\/([^/]+)\/decision$/.exec(path)) && method === "POST") {
        const target = find(decodeURIComponent(match[1]));
        const action = body?.action;
        if (action !== "approve" && action !== "request-changes") {
          return respond(400, { error: "action must be approve or request-changes" });
        }
        target.workflow = {
          ...target.workflow,
          stage: action === "approve" ? "approved" : "changes_requested",
          role: target.workflow?.kind === "epic" ? "lead" : action === "approve" ? "" : "dev",
        };
        if (body?.comment) {
          target.comments = [
            ...(target.comments || []),
            {
              id: `c${state.nextCommentId++}`,
              author: { kind: "user" },
              body: body.comment,
              created_at: new Date().toISOString(),
            },
          ];
        }
        target.updated_at = new Date().toISOString();
        return respond(200, publicTicket(target));
      }
      if ((match = /^\/v1\/tickets\/([^/]+)\/comments$/.exec(path)) && method === "POST") {
        const target = find(decodeURIComponent(match[1]));
        const created = {
          id: `c${state.nextCommentId++}`,
          author: { kind: "user" },
          body: body.body,
          created_at: new Date().toISOString(),
        };
        target.comments = [...(target.comments || []), created];
        return respond(201, created);
      }
      return respond(404, { error: `no route for ${method} ${path}` });
    } catch (error) {
      if (error instanceof HttpProblem) {
        return route.fulfill({
          status: error.status,
          contentType: "application/json",
          body: JSON.stringify({ error: error.message }),
        });
      }
      throw error;
    }
  }

  return {
    state,
    count,
    last,
    get tickets() {
      return state.tickets;
    },
    setTickets(next) {
      state.tickets = clone(next);
    },
    get agents() {
      return state.agents;
    },
    setAgents(next) {
      state.agents = clone(next);
    },
    // Leaves matching requests unanswered until release(); arrived resolves
    // once one is waiting.
    hold(method, prefix) {
      const held = { method, prefix };
      const arrived = new Promise((resolve) => {
        held.arrived = resolve;
      });
      held.released = new Promise((resolve) => {
        held.release = resolve;
      });
      state.held.push(held);
      return {
        arrived,
        release() {
          state.held = state.held.filter((one) => one !== held);
          held.release();
        },
      };
    },
    setWorkflow(on) {
      state.workflow = on;
    },
    addMessage(message) {
      state.inbox.push(clone(message));
    },
    addEntries(agent, entries) {
      state.transcripts[agent] = [...(state.transcripts[agent] || []), ...clone(entries)];
    },
    async install(page) {
      await page.route("**/v1/**", handle);
    },
  };
}

class HttpProblem extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

// Runs in the page: forces document.visibilityState for polling tests.
export function setVisibilityInPage(visibility) {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => visibility,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}
