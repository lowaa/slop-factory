// A mock of the daemon for working on the UI without one (see ../README.md).
// Everything lives in memory: restarting it, or POSTing /reset, restores the
// sample tickets.
//
//   node mock/server.mjs            # 127.0.0.1:8787
//   PORT=9000 node mock/server.mjs  # another port
//
// The UI in dev proxies /api here (VITE_API_PROXY overrides the target).

import http from "node:http";
import { FakeApi, Refusal } from "./api.mjs";
import { sampleTickets } from "./sample_tickets.mjs";
import { JSON_TYPE, STREAM_TYPE, requestOf, statusOf, streamEnd, streamMessage } from "./wire.mjs";

const MAX_BODY = 12 * 1024 * 1024;

async function bodyOf(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) throw new Refusal("resource_exhausted", "the request is too large");
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

function sendJSON(res, status, value) {
  res.writeHead(status, { "Content-Type": JSON_TYPE });
  res.end(JSON.stringify(value));
}

// Stays open while the session may grow, as the daemon's does.
function streamTranscript(res, fake, method, request) {
  res.writeHead(200, { "Content-Type": STREAM_TYPE });
  const send = (item) => res.write(streamMessage(fake.encode(method, item)));
  let after = Number(request.after ?? 0);
  const more = (query) => {
    const { entries } = fake.transcript(query);
    for (const entry of entries) send({ entry });
    after = Math.max(after, ...entries.map((e) => e.pos));
  };
  send({ opened: {} });
  more(request);
  if (!request.follow || !fake.isLive(request.target)) {
    res.end(streamEnd());
    return;
  }
  const grown = () => more({ target: request.target, after });
  fake.growth.addEventListener(request.target, grown);
  res.on("close", () => fake.growth.removeEventListener(request.target, grown));
}

export function createMockServer(fake, { onReset } = {}) {
  return http.createServer(async (req, res) => {
    const path = new URL(req.url, "http://mock").pathname;
    try {
      if (onReset && req.method === "POST" && path === "/reset") {
        onReset();
        sendJSON(res, 200, { ok: true });
        return;
      }
      const streams = req.headers["content-type"] === STREAM_TYPE;
      const body = await bodyOf(req);
      const call = req.method === "POST" && path.startsWith("/api/")
        ? FakeApi.parse(path.slice("/api".length), streams ? requestOf(body) : JSON.parse(body.toString()))
        : null;
      if (!call) sendJSON(res, 404, { code: "unimplemented", message: `no ${req.method} ${path}` });
      else if (streams) streamTranscript(res, fake, call.method, call.request);
      else sendJSON(res, 200, fake.answer(call.method, call.request));
    } catch (error) {
      const refusal = error instanceof Refusal ? error : new Refusal("invalid_argument", String(error));
      sendJSON(res, statusOf(refusal.code), refusal);
    }
  });
}

if (import.meta.main ?? process.argv[1] === import.meta.filename) {
  const host = process.env.MOCK_HOST || "127.0.0.1";
  const port = Number(process.env.PORT || process.env.MOCK_PORT || 8787);
  const fake = new FakeApi({ tickets: sampleTickets() });
  const onReset = () => Object.assign(fake, new FakeApi({ tickets: sampleTickets() }));
  const server = createMockServer(fake, { onReset });
  server.listen(port, host, () => {
    console.log(`slop-bot mock API on http://${host}:${server.address().port} (${fake.tickets.length} sample tickets)`);
  });
}
