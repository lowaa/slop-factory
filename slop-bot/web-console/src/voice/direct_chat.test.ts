import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient, createRouterTransport, type ServiceImpl } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ChatMessageSchema, ChatSchema, ChatService, PromptAction, type SendPromptRequest } from "../../../webapi/gen/slopbot/web/v1/chat_pb";
import { DirectChat } from "./direct_chat";
import type { FollowEvent, Prompt } from "./voice_chat";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

const direct = (service: Partial<ServiceImpl<typeof ChatService>>) =>
  new DirectChat(createClient(ChatService, createRouterTransport(({ service: serve }) => { serve(ChatService, service); })));

const chat = create(ChatSchema, { id: 7n, title: "Seven", scope: { kind: "global" }, live: true, turnId: 9n, queued: [12n],
  activity: "2026-01-01T12:00:00Z", settings: { harness: "pi", model: "m", effort: "high", mode: "management", repository: "sample" } });
const message = (id: bigint, fields: MessageInitShape<typeof ChatMessageSchema> = {}) =>
  create(ChatMessageSchema, { id, role: "assistant", body: "m" + id, turnId: 9n, ...fields });
const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => message(BigInt(from + i)));

function brief(event: FollowEvent) {
  if (event.kind === "status") return event.status;
  return `${event.kind}@${event.cursor}:${event.messages.map(({ id }) => id).join()}`;
}

function record(client: DirectChat, cursor: string) {
  const events: string[] = [];
  const stop = client.follow("7", cursor, event => { events.push(brief(event)); });
  return { events, stop };
}

const ids = (from: number, to: number) => range(from, to).map(({ id }) => id).join();
const forever = () => new Promise<never>(() => {});

it("divides a backlog of several batches at the newest message when it connected", async () => {
  const after: bigint[] = [];
  const { events, stop } = record(direct({
    getChat: () => ({ chat, messages: [message(40n)], cursor: 40n }),
    async *followChat(request) {
      after.push(request.after);
      yield { chat, messages: range(5, 36), cursor: 36n };
      yield { chat, messages: range(37, 42), cursor: 42n };
      yield { chat, cursor: 42n };
      await forever();
    },
  }), "4");
  await vi.advanceTimersByTimeAsync(10);
  stop();
  expect(after).toEqual([4n]);
  expect(events).toEqual([
    "connecting", "update@36:" + ids(5, 36), "update@40:" + ids(37, 40), "live", "update@42:41,42", "update@42:",
  ]);
});

it("reconnects from the last message given and drops what is sent again", async () => {
  const after: bigint[] = [];
  const { events, stop } = record(direct({
    getChat: () => ({ chat, cursor: after.length ? 6n : 5n }),
    async *followChat(request) {
      after.push(request.after);
      yield { chat, messages: [message(5n), ...(after.length > 1 ? [message(6n)] : [])], cursor: after.length > 1 ? 6n : 5n };
      if (after.length === 1) throw new ConnectError("lost", Code.Unavailable);
      await forever();
    },
  }), "4");
  await vi.advanceTimersByTimeAsync(600);
  stop();
  expect(after).toEqual([4n, 5n]);
  expect(events).toEqual(["connecting", "update@5:5", "live", "reconnecting", "reconnecting", "update@6:6", "live"]);
});

it("gives an expired or unreadable cursor's replacement as history", async () => {
  const service = {
    getChat: () => ({ chat, messages: [message(20n)], cursor: 20n }),
    async *followChat({ after }: { after: bigint }) {
      if (after !== 20n) throw new ConnectError("expired", Code.OutOfRange);
      yield { chat, cursor: 20n };
      await forever();
    },
  };
  const expired = record(direct(service), "4");
  const unreadable = record(direct(service), "not a cursor");
  await vi.advanceTimersByTimeAsync(10);
  expired.stop();
  unreadable.stop();
  expect(expired.events).toEqual(["connecting", "connecting", "history@20:20", "update@20:", "live"]);
  expect(unreadable.events).toEqual(["connecting", "history@20:20", "update@20:", "live"]);
});

it("becomes live when a purge took the newest message", async () => {
  const { events, stop } = record(direct({
    getChat: () => ({ chat, cursor: 9n }),
    async *followChat() { yield { chat, cursor: 4n }; await forever(); },
  }), "4");
  await vi.advanceTimersByTimeAsync(10);
  stop();
  expect(events.at(-1)).toBe("live");
});

it("gives nothing after it is stopped, and does not retry a missing chat", async () => {
  const follow = vi.fn(async function* () {
    yield { chat, messages: [message(5n)], cursor: 5n };
    yield { chat, messages: [message(6n)], cursor: 6n };
  });
  const events: string[] = [];
  const stop = direct({ getChat: () => ({ chat, cursor: 5n }), followChat: follow }).follow("7", "4", event => {
    events.push(brief(event));
    if (event.kind === "update") stop();
  });
  const missing = record(direct({ getChat() { throw new ConnectError("gone", Code.NotFound); } }), "4");
  await vi.advanceTimersByTimeAsync(30000);
  missing.stop();
  expect(events).toEqual(["connecting", "update@5:5"]);
  expect(missing.events).toEqual(["connecting", "unavailable"]);
});

it("refuses another chat's answer", async () => {
  await expect(direct({ getChat: () => ({ chat, cursor: 1n }) }).open("8")).rejects.toMatchObject({ outcome: "unknown" });
});

it("sends each action once with its turn, and keeps retries identical", async () => {
  const sent: SendPromptRequest[] = [];
  const client = direct({ sendPrompt(request) { sent.push(request); return { messageId: 31n }; } });
  const prompt: Prompt = { chat: "7", requestId: "r1", text: "Go", action: "queue", turn: "9" };
  expect(await client.send(prompt)).toEqual({ message: "31" });
  await client.send(prompt);
  await client.send({ chat: "7", requestId: "r2", text: "Go", action: "start" });
  await client.send({ chat: "7", requestId: "r3", text: "Go", action: "join", turn: "9" });
  expect(sent[1]).toEqual(sent[0]);
  expect(sent.map(({ id, action, turnId, requestId }) => [id, action, turnId, requestId])).toEqual([
    [7n, PromptAction.QUEUE, 9n, "r1"], [7n, PromptAction.QUEUE, 9n, "r1"], [7n, PromptAction.SEND, 0n, "r2"],
    [7n, PromptAction.JOIN, 9n, "r3"],
  ]);
});

it.each([
  [Code.InvalidArgument, "start", "refused", "invalid"],
  [Code.NotFound, "start", "refused", "missing"],
  [Code.ResourceExhausted, "queue", "refused", "busy"],
  [Code.FailedPrecondition, "queue", "refused", "changed"],
  [Code.AlreadyExists, "start", "refused", "conflict"],
  [Code.FailedPrecondition, "steer", "unknown", "changed"],
  [Code.Unavailable, "start", "unknown", "unreachable"],
  [Code.DeadlineExceeded, "start", "unknown", "unreachable"],
  [Code.Internal, "start", "unknown", "unreachable"],
] as const)("reports code %s on %s as %s: %s, without retrying", async (code, action, outcome, reason) => {
  const sendPrompt = vi.fn(() => { throw new ConnectError("no", code); });
  await expect(direct({ sendPrompt }).send({ chat: "7", requestId: "r", text: "Go", action, turn: "9" }))
    .rejects.toMatchObject({ outcome, reason });
  expect(sendPrompt).toHaveBeenCalledTimes(1);
});

it("refuses IDs that aren't numbers before calling the service", async () => {
  const client = direct({});
  await expect(client.open("0")).rejects.toMatchObject({ outcome: "refused", reason: "invalid" });
  await expect(client.cancel("7", "x")).rejects.toMatchObject({ outcome: "refused", reason: "invalid" });
});

const stopping = (code?: Code) =>
  direct({ stopTurn() { if (code) throw new ConnectError("no", code); return {}; } }).cancel("7", "9");

it("tells a cancelled turn from one that isn't running and from no answer", async () => {
  expect(await stopping()).toBe("cancelled");
  expect(await stopping(Code.FailedPrecondition)).toBe("not_running");
  await expect(stopping(Code.Unavailable)).rejects.toMatchObject({ outcome: "unknown" });
});

it("names the turn each prompt starts, and keeps states and pages in plain values", async () => {
  const user = { role: "user", requestId: "r" };
  const client = direct({
    getChat: () => ({ chat: { ...chat, unnamed: true, createdAt: "2026-01-01T09:00:00Z" }, cursor: 12n, messages: [
      message(9n, { ...user, action: PromptAction.SEND, turnId: 0n }), message(10n),
      message(11n, { ...user, action: PromptAction.STEER }), message(12n, { ...user, action: PromptAction.QUEUE }),
      message(13n, { ...user, action: PromptAction.JOIN }),
    ] }),
    listChats: ({ pageToken, search }) => ({ chats: [{ ...chat, unnamed: true, createdAt: "2026-01-01T09:00:00Z" }], nextPageToken: pageToken ? "" : search + "-2" }),
  });
  const { messages, chat: state } = await client.open("7");
  expect(messages.map(({ turn, requestId }) => [turn, requestId])).toEqual([["9", "r"], ["9", undefined], ["9", "r"], ["12", "r"], ["9", "r"]]);
  expect(state).toEqual({
    id: "7", title: "Seven", scope: { kind: "global", target: "" }, archived: false, working: true, turn: "9",
    canSteer: false, queued: ["12"], resumable: false, workspaceUnavailable: false,
    unnamed: true, created: "2026-01-01T09:00:00Z",
    activity: "2026-01-01T12:00:00Z", settings: { harness: "pi", model: "m", effort: "high", mode: "management" },
  });
  expect(await client.list({ search: "x" })).toEqual({ chats: [state], next: "x-2" });
  expect((await client.list({ page: "x-2" })).next).toBeUndefined();
});

it("lists one scope's, most recently active first", async () => {
  const listChats = vi.fn(() => ({}));
  await direct({ listChats }).list({ recent: true, scope: { kind: "ticket", target: "7" }, size: 100 });
  expect(listChats).toHaveBeenCalledWith(expect.objectContaining({ recent: true, scope: expect.objectContaining({ kind: "ticket", target: "7" }), pageSize: 100 }), expect.anything());
});

it("renames a chat, and nothing else of it", async () => {
  const updateChat = vi.fn(() => ({ chat: { ...chat, title: "Mars" } }));
  expect(await direct({ updateChat }).rename("7", "Mars")).toMatchObject({ id: "7", title: "Mars" });
  const [[asked]] = updateChat.mock.calls as unknown as [[Record<string, unknown>]];
  expect(asked).toMatchObject({ id: 7n, title: "Mars" });
  expect([asked.pinned, asked.archived, asked.settings]).toEqual([undefined, undefined, undefined]);
  const failing = (code: Code) => direct({ updateChat() { throw new ConnectError("no", code); } }).rename("7", "Mars");
  await expect(failing(Code.NotFound)).rejects.toMatchObject({ reason: "missing" });
  await expect(failing(Code.Unavailable)).rejects.toMatchObject({ outcome: "unknown" });
  await direct({ updateChat }).rename("7", "Venus", { ifUnnamed: true });
  expect(updateChat.mock.calls.map(([request]: unknown[]) => (request as { ifUnnamed: boolean }).ifUnnamed)).toEqual([false, true]);
});

// So many full batches, and then two more messages.
const batches = (count: number) => async function* () {
  for (let at = 0; at < count; at++) yield { chat, messages: range(at * 32 + 1, at * 32 + 32), cursor: 0n };
  yield { chat, messages: range(count * 32 + 1, count * 32 + 2), cursor: 0n };
  await forever();
};

it("reads on past a full batch for how a chat began, up to a point", async () => {
  expect(await direct({ followChat: batches(2) }).beginning("7")).toHaveLength(66);
  expect(await direct({ followChat: batches(12) }).beginning("7")).toHaveLength(320);
});

it("reads how a chat began, and no more of it", async () => {
  let following: AbortSignal | undefined;
  const followChat = vi.fn(async function* (_: unknown, { signal }: { signal: AbortSignal }) {
    following = signal;
    yield { chat, messages: [message(1n, { role: "user" }), message(2n)], cursor: 2n };
    yield { chat, messages: [message(3n)], cursor: 3n };
  });
  expect((await direct({ followChat }).beginning("7")).map(({ id }) => id)).toEqual(["1", "2"]);
  expect(followChat).toHaveBeenCalledWith(expect.objectContaining({ id: 7n, after: 0n }), expect.anything());
  expect(following?.aborted).toBe(true);
  await expect(direct({ followChat() { throw new ConnectError("no", Code.NotFound); } }).beginning("7")).rejects.toMatchObject({ reason: "missing" });
});

it("creates a chat, and says whether one may have been made", async () => {
  const wanted = { requestId: "r", title: "New", scope: { kind: "global", target: "" }, settings: { harness: "pi", model: "", effort: "", mode: "developer" } };
  const createChat = vi.fn(() => ({ chat }));
  expect(await direct({ createChat }).create(wanted)).toMatchObject({ id: "7", title: "Seven" });
  const { scope, settings, ...plain } = wanted;
  expect(createChat).toHaveBeenCalledWith(expect.objectContaining({
    ...plain, scope: expect.objectContaining(scope), settings: expect.objectContaining(settings),
  }), expect.anything());
  const failing = (code: Code) => direct({ createChat() { throw new ConnectError("no", code); } }).create(wanted);
  await expect(failing(Code.NotFound)).rejects.toMatchObject({ outcome: "refused", reason: "missing" });
  await expect(failing(Code.AlreadyExists)).rejects.toMatchObject({ outcome: "refused", reason: "conflict" });
  await expect(failing(Code.Unavailable)).rejects.toMatchObject({ outcome: "unknown" });
  await expect(direct({ createChat: () => ({}) }).create(wanted)).rejects.toMatchObject({ outcome: "unknown" });
});
