import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { queryOptions } from "@tanstack/react-query";
import { ChatService, PromptAction, type ChatMessage, type GetChatResponse, type FollowChatResponse } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { EntrySchema, TranscriptCursorSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { pageSize, type TranscriptSource } from "./transcript_reader";

export const chats = createClient(ChatService, createConnectTransport({ baseUrl: "/api" }));
export const timeoutMs = 15000;
export const chatOptions = queryOptions({
  queryKey: ["chat-options"],
  queryFn: ({ signal }) => chats.getChatOptions({}, { signal, timeoutMs }),
});

export function formText(data: FormData, name: string) {
  const value = data.get(name);
  return typeof value === "string" ? value.trim() : "";
}

export function requestId() {
  // getRandomValues also works on explicitly configured HTTP listeners.
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, "0")).join("");
}

export function problem(error: unknown) {
  switch (ConnectError.from(error).code) {
    case Code.InvalidArgument: return "Check the title, scope, model, effort and message length.";
    case Code.NotFound: return "Ticket or conversation unavailable.";
    case Code.ResourceExhausted: return "All turns or queue slots are busy. Try again later.";
    case Code.FailedPrecondition: return "Check the current turn, workspace and harness before retrying.";
    default: return "Couldn’t confirm delivery. Retry unchanged to check the original request.";
  }
}

function entry(message: ChatMessage) {
  const { id, role, body, sentAt, action } = message;
  const kind = action === PromptAction.STEER ? "Steer" : action === PromptAction.QUEUE ? "Follow-up" : role;
  const text = role === "tool" ? body.replace(/^tool_started /, "Started ").replace(/^tool_ended /, "Finished ") : body;
  return create(EntrySchema, { position: id, kind, text, at: sentAt });
}

export function chatSource(id: bigint): TranscriptSource {
  const cursor = (position: bigint) => create(TranscriptCursorSchema, { position, agent: String(id) });
  function batch(page: GetChatResponse | FollowChatResponse) {
    if (page.chat?.id !== id) throw new Error("Unexpected conversation");
    return { chat: page.chat, cursor: cursor(page.cursor), entries: page.messages.map(entry), ended: false };
  }

  return {
    unavailable: "Chat unavailable",
    async page(signal, before) {
      const page = await chats.getChat({ id, pageSize, before: before?.position }, { signal, timeoutMs });
      return { ...batch(page), older: page.older ? cursor(page.older) : undefined };
    },
    async *follow(signal, after) {
      for await (const page of chats.followChat({ id, after: after.position }, { signal })) yield batch(page);
    },
  };
}
