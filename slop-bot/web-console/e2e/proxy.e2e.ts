import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer, request } from "node:http";
import { test } from "node:test";
import { startVite } from "./proxy.ts";

function probe(url: string, headers: Record<string, string>) {
  return new Promise<number | undefined>((accept, reject) => {
    const req = request(url, { headers }, response => {
      response.resume();
      accept(response.statusCode);
    });
    req.on("upgrade", (response, socket) => { socket.destroy(); accept(response.statusCode); });
    req.on("error", reject);
    req.end();
  });
}

await test("Vite checks the source before translating HTTP and WebSocket headers", async t => {
  const seen: string[] = [];
  const backend = createServer((req, res) => {
    seen.push(`${req.headers.origin} ${req.headers.host} ${req.url}`);
    res.end();
  });
  backend.on("upgrade", (req, socket) => {
    seen.push(`${req.headers.origin} ${req.headers.host} ${req.url}`);
    socket.end("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n");
  });
  backend.listen(0, "127.0.0.1");
  t.after(() => { backend.close(); });
  await once(backend, "listening");
  const address = backend.address();
  assert.ok(address && typeof address === "object");
  const host = "127.0.0.1:" + address.port;
  const target = "http://" + host;
  const vite = await startVite(target);
  t.after(() => vite.close());
  const origin = vite.origin;
  const ws = { Connection: "Upgrade", Upgrade: "websocket" };
  const media = origin + "/media/item";
  const terminal = origin + "/terminal/session";
  assert.equal(await probe(media, { "Sec-Fetch-Site": "same-origin" }), 200);
  assert.equal(await probe(terminal, { ...ws, origin }), 101);
  assert.equal(await probe(terminal, ws), 404);
  assert.equal(await probe(terminal, { ...ws, origin: target }), 404);
  assert.equal(await probe(media, { origin, Host: "foreign.invalid" }), 403);
  assert.equal(await probe(media, { origin, "Sec-Fetch-Site": "cross-site" }), 404);
  assert.equal(await probe(media, {}), 404);
  assert.deepEqual(seen, [target + " " + host + " /media/item", target + " " + host + " /terminal/session"]);
});
