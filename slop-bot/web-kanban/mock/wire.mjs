// Connect's protocol, as far as the mocks need it: JSON, and streams of it.

import { toBinary, toJson } from "@bufbuild/protobuf";

const STATUS = {
  invalid_argument: 400,
  failed_precondition: 400,
  unauthenticated: 401,
  permission_denied: 403,
  not_found: 404,
  resource_exhausted: 429,
  unimplemented: 501,
  unavailable: 503,
};

export const JSON_TYPE = "application/json";
export const STREAM_TYPE = "application/connect+json";

export const statusOf = (code) => STATUS[code] ?? 500;

export function errorDetail(schema, message) {
  return {
    type: schema.typeName,
    value: Buffer.from(toBinary(schema, message)).toString("base64").replace(/=+$/, ""),
    debug: toJson(schema, message),
  };
}

function envelope(flags, value) {
  const data = Buffer.from(JSON.stringify(value));
  const head = Buffer.alloc(5);
  head.writeUInt8(flags, 0);
  head.writeUInt32BE(data.length, 1);
  return Buffer.concat([head, data]);
}

export const streamMessage = (value) => envelope(0, value);
export const streamEnd = (error) => envelope(2, error ? { error } : {});

// The one message of a stream's request.
export const requestOf = (body) => JSON.parse(body.subarray(5).toString());
