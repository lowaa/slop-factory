import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, randomUUID } from "node:crypto";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { createServer, request, type ServerResponse } from "node:http";
import { createServer as tlsServer } from "node:https";
import { join } from "node:path";
import { executable } from "./fixture.ts";

const host = "desk.example.test";
export const origin = "https://" + host;

function certificate(home: string) {
  const keyFile = join(home, "key.pem");
  const cert = execFileSync(executable("openssl"), [
    "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
    "-days", "1", "-subj", "/CN=" + host, "-addext", "subjectAltName=DNS:" + host, "-keyout", keyFile,
  ]);
  const key = readFileSync(keyFile);
  const spki = createPublicKey(key).export({ type: "spki", format: "der" });
  return { key, cert, pin: createHash("sha256").update(spki).digest("base64") };
}

export async function gateway(home: string, backend: string) {
  const { key, cert, pin } = certificate(home);
  const session = randomUUID();
  const streams = new Set<ServerResponse>();
  const state = { admitted: false, oldWorker: true, offline: false, upgradesDenied: 0 };
  const tls = tlsServer({ key, cert }, (req, res) => {
    if (req.headers.host !== host || req.headers.cookie !== "session=" + session) {
      res.writeHead(403).end("gateway denied");
      return;
    }
    if (state.offline && req.url?.startsWith("/api/")) {
      res.writeHead(503).end();
      return;
    }
    if (state.oldWorker && req.url === "/worker.js") {
      res.writeHead(200, { "Content-Type": "application/javascript" })
        .end('self.oninstall = e => e.waitUntil(caches.open("slop-bot-static-old"));');
      return;
    }
    // Keep Host and Origin intact. Never pass gateway credentials upstream.
    const headers = { ...req.headers };
    delete headers.cookie;
    delete headers.authorization;
    const upstream = request(backend, { method: req.method, path: req.url, headers }, response => {
      if (req.url?.endsWith("/FollowActivity")) streams.add(res);
      res.writeHead(response.statusCode!, response.headers);
      response.pipe(res);
      response.on("error", () => res.destroy());
    });
    upstream.on("error", () => res.destroy());
    res.on("close", () => { streams.delete(res); upstream.destroy(); });
    req.pipe(upstream);
  });
  tls.on("upgrade", (req, socket) => {
    if (req.headers.cookie !== "session=" + session) state.upgradesDenied++;
    socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
  });

  // Chromium's entire network is one CONNECT target. Even literal loopback
  // addresses go through this boundary, with no DNS or outbound dial.
  const network = createServer((_, res) => res.writeHead(403).end("network denied"));
  network.on("connect", (req, socket, head) => {
    if (!state.admitted || req.url !== host + ":443") {
      socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
      return;
    }
    socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
    if (head.length) socket.unshift(head);
    tls.emit("connection", socket);
  });
  network.listen(0, "127.0.0.1");
  await once(network, "listening");
  const address = network.address();
  assert.ok(address && typeof address === "object");
  return {
    state,
    cookie: { name: "session", value: session, url: origin, secure: true, httpOnly: true },
    args: [
      "--proxy-server=http://127.0.0.1:" + address.port, "--proxy-bypass-list=<-loopback>",
      "--ignore-certificate-errors-spki-list=" + pin,
    ],
    disconnect() {
      assert.ok(streams.size);
      for (const stream of streams) stream.destroy();
    },
    close() { network.close(); tls.closeAllConnections(); },
  };
}
