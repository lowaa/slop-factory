import type { MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AttachmentService, type UploadAttachmentRequestSchema } from "../../webapi/gen/slopbot/v1/attachment_pb";
import type { Event, Message } from "../../webapi/gen/slopbot/v1/common_pb";
import { DaemonService, type Status } from "../../webapi/gen/slopbot/v1/daemon_pb";
import { type CancelDependents, ErrorDetailSchema } from "../../webapi/gen/slopbot/v1/error_pb";
import { MessageService } from "../../webapi/gen/slopbot/v1/message_pb";
import { ObserveService, type StreamTranscriptRequestSchema, type TranscriptEntry } from "../../webapi/gen/slopbot/v1/observe_pb";
import {
  type Comment,
  type CreateTicketRequestSchema,
  type Ticket,
  TicketService,
  type UpdateTicketRequestSchema,
} from "../../webapi/gen/slopbot/v1/ticket_pb";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb";

export type { Event, Message, Principal } from "../../webapi/gen/slopbot/v1/common_pb";
export type { AgentStatus } from "../../webapi/gen/slopbot/v1/daemon_pb";
export type { TranscriptEntry } from "../../webapi/gen/slopbot/v1/observe_pb";
export type { Comment, HarnessRun, Ticket, WorkflowPR } from "../../webapi/gen/slopbot/v1/ticket_pb";
export type { CancelDependents } from "../../webapi/gen/slopbot/v1/error_pb";
export type NewTicket = MessageInitShape<typeof CreateTicketRequestSchema>;
export type TicketChange = Omit<MessageInitShape<typeof UpdateTicketRequestSchema>, "id" | "$typeName">;

// The daemon gives an ordinary call 15 seconds to be answered: one that hangs
// would otherwise hold up whatever waits for it for good.
const TIMEOUT_MS = 20_000;
// And an image five minutes, for a slow phone.
const UPLOAD_TIMEOUT_MS = 5 * 60_000;

// The page's own origin, not under the /kanban/ it is served from.
const transport = createConnectTransport({ baseUrl: "/api", defaultTimeoutMs: TIMEOUT_MS });
const tickets = createClient(TicketService, transport);
const daemon = createClient(DaemonService, transport);
const messages = createClient(MessageService, transport);
const observe = createClient(ObserveService, transport);
const attachments = createClient(AttachmentService, transport);
const web = createClient(WebService, transport);

export class ApiError extends Error {
  readonly code: Code;
  // The daemon's own name for the refusal ("ticket_waited_on"), for the UI to
  // act on one without matching its text.
  readonly reason: string;
  // What waits on a ticket whose cancelling needs a choice about it.
  readonly dependents?: CancelDependents;

  constructor(cause: unknown, message?: string) {
    const error = ConnectError.from(cause);
    super(message ?? error.rawMessage, { cause });
    this.name = "ApiError";
    this.code = error.code;
    const detail = error.findDetails(ErrorDetailSchema)[0];
    this.reason = detail?.code ?? "";
    this.dependents = detail?.dependents;
  }

  get notFound(): boolean {
    return this.code === Code.NotFound;
  }

  // What was asked no longer fits how things stand.
  get outdated(): boolean {
    return this.code === Code.FailedPrecondition;
  }
}

function apiError(cause: unknown, outcome = ""): ApiError {
  switch (ConnectError.from(cause).code) {
    case Code.DeadlineExceeded:
      return new ApiError(cause, `The daemon didn't answer in time.${outcome}`);
    // The browser asks for web.token itself, and remembers it for the page.
    case Code.Unauthenticated:
      return new ApiError(cause, "The daemon asks for its web token. Reload the page to enter it.");
    default:
      return new ApiError(cause);
  }
}

async function read<T>(call: Promise<T>): Promise<T> {
  try {
    return await call;
  } catch (cause) {
    throw apiError(cause);
  }
}

async function change<T>(call: Promise<T>): Promise<T> {
  try {
    return await call;
  } catch (cause) {
    throw apiError(cause, " It may still have gone through.");
  }
}

// The daemon always sends the message a call is for.
function sent<T>(value: T | undefined): T {
  if (value === undefined) throw new Error("The daemon's answer was empty");
  return value;
}

async function* transcript(
  request: MessageInitShape<typeof StreamTranscriptRequestSchema>,
  options: { signal?: AbortSignal; timeoutMs?: number } = {},
): AsyncGenerator<TranscriptEntry> {
  try {
    for await (const { item } of observe.streamTranscript(request, options)) {
      if (item.case === "entry") yield item.value;
    }
  } catch (cause) {
    throw apiError(cause);
  }
}

export const api = {
  listTickets: async (): Promise<Ticket[]> => (await read(tickets.listTickets({}))).tickets,
  status: async (): Promise<Status> => sent((await read(daemon.getStatus({}))).status),
  activity: async (): Promise<Event[]> => (await read(daemon.listActivity({}))).events,
  getTicket: async (id: string): Promise<Ticket> => sent((await read(tickets.getTicket({ id }))).ticket),
  createTicket: async (input: NewTicket): Promise<void> => {
    await change(tickets.createTicket(input));
  },
  updateTicket: async (id: string, fields: TicketChange): Promise<void> => {
    await change(tickets.updateTicket({ ...fields, id }));
  },
  // The answer is what the user should know of the delete: that a GitHub
  // issue stays where only slop-bot's copy went.
  deleteTicket: async (id: string): Promise<string> => (await change(tickets.deleteTicket({ id }))).note,
  assignTicket: async (id: string, assignee: string): Promise<void> => {
    await change(tickets.assignTicket({ id, assignee }));
  },
  addComment: async (id: string, body: string): Promise<Comment> =>
    sent((await change(tickets.commentOnTicket({ id, body }))).comment),
  // `reviewed` are the commits an approval is for, by pull request.
  decideTicket: async (id: string, action: "approve" | "request-changes", comment: string, reviewed: Record<string, string>): Promise<void> => {
    await change(tickets.reviewDecision({ id, action, comment, reviewed }));
  },
  // Resolves with the image's address.
  uploadAttachment: async (input: MessageInitShape<typeof UploadAttachmentRequestSchema>): Promise<string> =>
    (await change(attachments.uploadAttachment(input, { timeoutMs: UPLOAD_TIMEOUT_MS }))).url,
  inbox: async (): Promise<Message[]> => (await read(messages.getInbox({}))).messages,
  inboxLog: async (): Promise<Message[]> => (await read(messages.getInboxLog({ target: "user" }))).messages,
  tell: async (to: string, text: string): Promise<void> => {
    await change(messages.tell({ to, text }));
  },
  ackInbox: async (ids: bigint[]): Promise<void> => {
    await change(messages.ackInbox({ ids }));
  },
  // The last `tail` entries, or those that end before a position.
  transcriptPage: async (target: string, tail: number, before = 0n): Promise<TranscriptEntry[]> => {
    const entries: TranscriptEntry[] = [];
    for await (const entry of transcript({ target, tail: BigInt(tail), before })) entries.push(entry);
    return entries;
  },
  // What the transcript has after a position and then gains, until the session
  // ends or the signal does.
  followTranscript: (target: string, after: bigint, signal: AbortSignal): AsyncGenerator<TranscriptEntry> =>
    transcript({ target, after, follow: true }, { signal, timeoutMs: 0 }),
  countPages: async (): Promise<number> => (await read(web.listPages({}))).pages.length,
};
