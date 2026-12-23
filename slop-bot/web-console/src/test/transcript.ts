import { create } from "@bufbuild/protobuf";
import { EntrySchema, TranscriptCursorSchema } from "../../../webapi/gen/slopbot/web/v1/web_pb";

export function cursor(position: bigint) {
  return create(TranscriptCursorSchema, { agent: "worker", position, fingerprint: `mark-${position}` });
}

export function batch(position: bigint, texts: string[], ended = false) {
  const start = position - BigInt(texts.length) + 1n;
  return {
    cursor: cursor(position), ended,
    entries: texts.map((text, i) => create(EntrySchema, { position: start + BigInt(i), kind: "assistant", text })),
  };
}
