import { fromJsonString } from "@bufbuild/protobuf";
import { MediaSchema, type Media } from "../../webapi/gen/slopbot/web/v1/media_pb";

export type Input =
  | { key: string; item: Media }
  | { key: string; file: File; request: XMLHttpRequest; percent: number; error?: string };

const uncertain = "Upload unconfirmed. Check My uploads before retrying.";

export function upload(file: File, key: string, change: (input: Input) => void) {
  const request = new XMLHttpRequest();
  const pending = { file, key, request, percent: 0 };
  function fail(error: string) {
    change({ ...pending, error });
  }
  request.upload.addEventListener("progress", event => {
    if (event.lengthComputable) change({ ...pending, percent: Math.floor(event.loaded * 100 / event.total) });
  });
  request.addEventListener("error", () => fail(uncertain));
  request.addEventListener("timeout", () => fail(uncertain));
  request.addEventListener("abort", () => fail("Cancelled. Check My uploads before retrying."));
  request.addEventListener("load", () => {
    if (request.status === 413) return fail("File too large or storage full.");
    if (request.status === 400) return fail("Check the file and its name.");
    if (request.status !== 201) return fail(uncertain);
    try {
      const item = fromJsonString(MediaSchema, request.responseText, { ignoreUnknownFields: true });
      if (!item.id || item.ticket) return fail(uncertain);
      change({ key, item });
    } catch {
      fail(uncertain);
    }
  });
  change(pending);
  try {
    request.open("POST", "/media/attachments");
    request.timeout = 300000;
    request.setRequestHeader("Content-Type", "application/octet-stream");
    request.setRequestHeader("X-File-Name", encodeURIComponent(file.name));
    request.send(file);
  } catch {
    fail("Couldn’t start upload.");
  }
}

export function reference({ id, ticket }: Media) {
  return { revisionId: id, ticket };
}
