import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { chats } from "./queries";
import { queryOptions } from "@tanstack/react-query";
import { PromptAction, type ChatMessage, type GetChatResponse, type FollowChatResponse } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { EntrySchema, TranscriptCursorSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { failure } from "./request_id";
import { pageSize, type TranscriptSource } from "./transcript_reader";

export { chats };
export const timeoutMs = 15000;
export const chatOptions = queryOptions({
  queryKey: ["chat-options"],
  queryFn: ({ signal }) => chats.getChatOptions({}, { signal, timeoutMs }),
});

export function formText(data: FormData, name: string) {
  const value = data.get(name);
  return typeof value === "string" ? value.trim() : "";
}

export function problem(error: unknown) {
  return failure(error, true).text;
}

// After a refusal nothing was accepted. After anything else the prompt may
// have been, so only the same request ID can be sent again. A refused steer
// counts as that too: it may have been recorded and then not delivered.
export function refused(error: unknown, action: PromptAction) {
  const { code } = ConnectError.from(error);
  if (code === Code.FailedPrecondition) return action !== PromptAction.STEER;
  return [Code.InvalidArgument, Code.NotFound, Code.ResourceExhausted].includes(code);
}

function entry(message: ChatMessage) {
  const { id, role, body, sentAt, action } = message;
  const kind = action === PromptAction.STEER ? "Steer" : action === PromptAction.QUEUE || action === PromptAction.JOIN ? "Follow-up" : role;
  const text = role === "tool" ? body.replace(/^tool_started /, "Started ").replace(/^tool_ended /, "Finished ") : body;
  return { ...create(EntrySchema, { position: id, kind, text, at: sentAt }), artifacts: message.artifacts };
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
