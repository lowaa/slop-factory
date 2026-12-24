// The daemon's calls as the kanban page makes them, answered from memory: for
// `npm run mock` and for the browser tests. Its state is JSON with the
// schema's own field names, and what it answers goes through the generated
// messages, which refuse a field the schema doesn't have.

import { create, fromJson, toJson } from "@bufbuild/protobuf";
import { AttachmentService } from "../../webapi/gen/slopbot/v1/attachment_pb.ts";
import { DaemonService } from "../../webapi/gen/slopbot/v1/daemon_pb.ts";
import { ErrorDetailSchema } from "../../webapi/gen/slopbot/v1/error_pb.ts";
import { MessageService } from "../../webapi/gen/slopbot/v1/message_pb.ts";
import { ObserveService } from "../../webapi/gen/slopbot/v1/observe_pb.ts";
import { TicketService } from "../../webapi/gen/slopbot/v1/ticket_pb.ts";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb.ts";
import { errorDetail } from "./wire.mjs";

const STATUSES = new Set(["preparing", "open", "in_progress", "discussion", "misconfigured", "done", "cancelled"]);

const METHODS = new Map(
  [TicketService, DaemonService, MessageService, ObserveService, AttachmentService, WebService].flatMap((service) =>
    service.methods.map((method) => [`/${service.typeName}/${method.name}`, method]),
  ),
);

// A refusal: Connect's name for its kind, and the daemon's own.
export class Refusal extends Error {
  constructor(code, message, reason = "", dependents = undefined) {
    super(message);
    this.code = code;
    this.reason = reason;
    // What waits on a ticket whose cancelling needs a choice, as the schema has it.
    this.dependents = dependents;
  }

  toJSON() {
    const detail = fromJson(ErrorDetailSchema, { code: this.reason, ...(this.dependents && { dependents: this.dependents }) });
    return { code: this.code, message: this.message, details: [errorDetail(ErrorDetailSchema, detail)] };
  }
}

const clone = (value) => structuredClone(value);
const now = () => new Date().toISOString();

// JSON has an int64 as a string, and leaves a zero out.
const int64 = (value) => Number(value ?? 0);

// A payload is JSON in bytes, which JSON has as base64.
const encoded = ({ payload, ...event }) => ({ ...event, payload: Buffer.from(JSON.stringify(payload ?? {})).toString("base64") });

function required(value, field) {
  if (!value?.trim()) throw new Refusal("invalid_argument", `${field} is required`);
  return value;
}

export class FakeApi {
  constructor({ tickets = [], transcripts = {}, inbox = [], agents = [], activity = [], workflow = true, endedPeers = [], deleteNotes = {}, pages = 1 } = {}) {
    Object.assign(this, clone({ tickets, transcripts, inbox, agents, activity, workflow, endedPeers, deleteNotes, pages }));
    this.nextTicketId = Math.max(0, ...tickets.map((t) => Number(t.id) || 0)) + 1;
    this.nextCommentId = 1 + tickets.reduce((n, t) => n + (t.comments?.length ?? 0), 0);
    this.nextImage = 8;
    this.growth = new EventTarget();
  }

  // The method at a path, and its request as JSON with the schema's names. A
  // field that holds its default isn't there.
  static parse(path, json) {
    const method = METHODS.get(path);
    if (!method) return null;
    return { method, request: toJson(method.input, fromJson(method.input, json), { useProtoFieldName: true }) };
  }

  answer(method, request) {
    const handler = this[method.name];
    if (!handler) throw new Refusal("unimplemented", `the mock has no ${method.name}`);
    return this.encode(method, handler.call(this, request));
  }

  encode(method, answer) {
    return toJson(method.output, fromJson(method.output, answer ?? {}));
  }

  find(id) {
    const found = this.tickets.find((t) => t.id === id);
    if (!found) throw new Refusal("not_found", `no ticket ${id}`, "ticket_not_found");
    return found;
  }

  ListPages() {
    const all = [
      { id: "kanban", name: "Kanban", summary: "See tickets", path: "/kanban/" },
      { id: "console", name: "Console", summary: "Run agents", path: "/manage/" },
    ];
    return { pages: all.slice(0, this.pages) };
  }

  GetStatus() {
    return { status: { agents: this.agents, autonomy: true, budget: 170, workflow: this.workflow } };
  }

  ListActivity() {
    return { events: this.activity.toReversed().map(encoded) };
  }

  ListTickets() {
    // Only GetTicket has the sessions.
    return { tickets: this.tickets.map((ticket) => ({ ...ticket, harnesses: [] })) };
  }

  GetTicket({ id }) {
    return { ticket: this.find(id) };
  }

  CreateTicket({ title, body = "", kind: asked, parent, repos = [], assign }) {
    const kind = asked === "epic" ? "epic" : "task";
    const at = now();
    const ticket = {
      id: String(this.nextTicketId++),
      title: required(title, "title"),
      body,
      status: "preparing",
      workflow: {
        kind,
        role: kind === "epic" ? "lead" : "",
        stage: kind === "epic" ? "lead_intake" : "dev_ready",
        epic_id: parent ?? "",
      },
      parent: parent ?? "",
      assignee: assign ? "maintainer" : "",
      created_by: { kind: "user" },
      repos,
      comments: [],
      created_at: at,
      updated_at: at,
    };
    this.tickets.push(ticket);
    return { ticket };
  }

  UpdateTicket({ id, repos, ...fields }) {
    const ticket = this.find(id);
    const { title, body, status, urgent, urgent_reason: reason } = fields;
    if (reason && urgent === undefined) throw new Refusal("invalid_argument", "an urgent reason needs urgent set with it");
    if (status !== undefined && !STATUSES.has(status)) throw new Refusal("invalid_argument", `no status ${status}`);
    if (title !== undefined) required(title, "title");
    if (ticket.github_issue && ((title ?? ticket.title) !== ticket.title || (body ?? ticket.body) !== ticket.body)) {
      throw new Refusal("failed_precondition", `title and body are locked by the linked GitHub issue #${ticket.github_issue.number}`);
    }
    Object.assign(ticket, fields, repos && { repos: repos.repos ?? [] }, { updated_at: now() });
    // What the change is to do, not the ticket's own.
    delete ticket.with_children;
    delete ticket.dependents;
    return { ticket };
  }

  DeleteTicket({ id }) {
    const ticket = this.find(id);
    this.tickets = this.tickets.filter((t) => t !== ticket);
    return { note: this.deleteNotes[id] ?? "" };
  }

  AssignTicket({ id, assignee = "" }) {
    const ticket = Object.assign(this.find(id), { assignee: assignee === "me" ? "maintainer" : assignee, updated_at: now() });
    return { ticket };
  }

  CommentOnTicket({ id, body }) {
    return { comment: this.comment(this.find(id), required(body, "body")) };
  }

  comment(ticket, body) {
    const comment = { id: `c${this.nextCommentId++}`, author: { kind: "user" }, body, created_at: now() };
    ticket.comments = [...(ticket.comments ?? []), comment];
    ticket.updated_at = comment.created_at;
    return comment;
  }

  ReviewDecision({ id, action, comment }) {
    const ticket = this.find(id);
    if (action !== "approve" && action !== "request-changes") throw new Refusal("invalid_argument", `no action ${action}`);
    const approved = action === "approve";
    const role = ticket.workflow?.kind === "epic" ? "lead" : approved ? "" : "dev";
    ticket.workflow = { ...ticket.workflow, stage: approved ? "approved" : "changes_requested", role };
    if (comment) this.comment(ticket, comment);
    return { ticket };
  }

  UploadAttachment({ filename = "image", content_type = "image/png" }) {
    const id = `a1b2c3d4e5f6071${this.nextImage++}.png`;
    return { id, url: `/v1/attachments/${id}`, name: filename, content_type, size: 4 };
  }

  GetInbox() {
    return { messages: this.inbox.filter((m) => m.status !== "read") };
  }

  GetInboxLog() {
    return { messages: this.inbox };
  }

  AckInbox({ ids = [] }) {
    const acked = this.inbox.filter((m) => ids.includes(String(m.id)));
    for (const message of acked) message.status = "read";
    return { read: acked.length };
  }

  Tell({ to, text }) {
    if (this.endedPeers.includes(to)) {
      throw new Refusal("not_found", `agents: no such agent, ticket with a live agent, or user: "${to}"`);
    }
    const id = Math.max(0, ...this.inbox.map((m) => m.id)) + 1;
    this.inbox.push({ id, from: "user", to, kind: "tell", body: text, status: "read", created_at: now(), answerable: true });
    return { recipients: 1 };
  }

  // What a transcript has for a request, and whether it may still grow.
  transcript({ target, ...range }) {
    const [after, before, tail] = [range.after, range.before, range.tail].map(int64);
    const entries = (this.transcripts[target] ?? []).filter((e) => e.pos > after && (!before || e.pos < before));
    return { entries: tail ? entries.slice(-tail) : entries, live: this.isLive(target) };
  }

  isLive(target) {
    return (
      this.agents.some((agent) => agent.id === target) ||
      this.tickets.some((t) => t.harnesses?.some((run) => run.agent === target && !run.ended))
    );
  }

  addEntries(target, entries) {
    this.transcripts[target] = [...(this.transcripts[target] ?? []), ...clone(entries)];
    this.growth.dispatchEvent(new Event(target));
  }
}
