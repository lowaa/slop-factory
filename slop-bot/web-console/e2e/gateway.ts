import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, randomUUID } from "node:crypto";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { createServer, request, type ClientRequest, type IncomingMessage, type ServerResponse } from "node:http";
import { createServer as tlsServer } from "node:https";
import type { Duplex } from "node:stream";
import { join } from "node:path";
import { executable } from "./fixture.ts";

const host = "desk.example.test";
export const origin = "https://" + host;
// Slop Voice, at the same name and another port, as Tailscale Serve has it.
export const voiceOrigin = origin + ":7440";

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

function tunnel(upstream: ClientRequest, socket: Duplex, head: Buffer) {
  socket.on("error", () => socket.destroy());
  socket.on("close", () => upstream.destroy());
  upstream.on("error", () => socket.destroy());
  upstream.on("response", response => { response.destroy(); socket.destroy(); });
  upstream.on("upgrade", (response, peer, extra) => {
    peer.on("error", () => socket.destroy());
    peer.on("close", () => socket.destroy());
    socket.on("close", () => peer.destroy());
    socket.write("HTTP/1.1 101 Switching Protocols\r\n");
    for (const [name, value] of Object.entries(response.headers)) socket.write(name + ": " + value + "\r\n");
    socket.write("\r\n");
    if (extra.length) socket.write(extra);
    if (head.length) peer.write(head);
    peer.pipe(socket).pipe(peer);
  });
  upstream.end();
}

// Loses the connection to ChatService alone, at a chosen point in a reply.
class ChatLink {
  down = false;
  // Set to lose the answer to the next such call after the daemon gave it.
  loseReceipt?: "SendPrompt" | "CreateChat";
  private cut?: { text: string; done: () => void };

  // Cuts the stream that next carries this text, then stays down.
  sever(text: string) {
    return new Promise<void>(done => { this.cut = { text, done }; });
  }

  refuses(req: IncomingMessage) {
    return this.down && req.url?.includes(".ChatService/");
  }

  loses(req: IncomingMessage, response: IncomingMessage, res: ServerResponse) {
    if (!this.loseReceipt || !req.url?.endsWith("/" + this.loseReceipt)) return false;
    this.loseReceipt = undefined;
    // Headers first: Chromium itself repeats a request cut before them.
    res.writeHead(response.statusCode!, response.headers).flushHeaders();
    response.on("end", () => res.destroy()).resume();
    return true;
  }

  watch(req: IncomingMessage, response: IncomingMessage, res: ServerResponse) {
    if (!req.url?.endsWith("/FollowChat")) return;
    response.on("data", (chunk: Buffer) => {
      if (!this.cut || !chunk.includes(this.cut.text)) return;
      this.down = true;
      this.cut.done();
      this.cut = undefined;
      // The browser keeps the part of the reply it already has.
      setImmediate(() => res.destroy());
    });
  }
}

// Slop Voice needs no sign-in here: a browser doesn't send one with a call to
// another origin.
function voiceServer(identity: { key: Buffer; cert: Buffer }, backend: () => string, signIn: () => boolean) {
  const forward = ({ method, url, headers }: IncomingMessage) => request(backend(), { method, path: url, headers: { ...headers, "x-forwarded-proto": "https" } });
  const server = tlsServer(identity, (req, res) => {
    if (signIn()) {
      res.writeHead(302, { Location: "https://sign-in.example.test/" }).end();
      return;
    }
    const upstream = forward(req);
    upstream.on("response", response => {
      res.writeHead(response.statusCode!, response.headers);
      response.pipe(res);
    });
    upstream.on("error", () => res.destroy());
    req.pipe(upstream);
  });
  const calls = new Set<Duplex>();
  server.on("upgrade", (req, socket, head) => {
    calls.add(socket);
    socket.on("close", () => calls.delete(socket));
    tunnel(forward(req), socket, head);
  });
  // Cuts every connection with no goodbye, as a phone out of reach does.
  const lose = () => { for (const socket of calls) socket.destroy(); };
  return { server, lose };
}

function signedIn(req: IncomingMessage, backend: string) {
  // Keep Host and Origin intact. Never pass gateway credentials upstream.
  const headers = { ...req.headers };
  delete headers.cookie;
  delete headers.authorization;
  return request(backend, { method: req.method, path: req.url, headers });
}

// direct is a host the browser reaches without the gateway, if any.
export async function gateway(home: string, backend: string, direct = "") {
  const { key, cert, pin } = certificate(home);
  const session = randomUUID();
  const streams = new Set<ServerResponse>();
  const chat = new ChatLink();
  const state = { admitted: false, oldWorker: true, offline: false, upgradesDenied: 0, answers: [] as string[],
    // Where Slop Voice listens, and whether its gateway wants a sign-in first.
    voice: "", voiceSignIn: false };
  function admitted(req: IncomingMessage) {
    return req.headers.host === host && req.headers.cookie === "session=" + session;
  }
  const forward = (req: IncomingMessage) => signedIn(req, backend);
  const { server: voice, lose: loseVoice } = voiceServer({ key, cert }, () => state.voice, () => state.voiceSignIn);
  const tls = tlsServer({ key, cert }, (req, res) => {
    if (!admitted(req)) {
      res.writeHead(403).end("gateway denied");
      return;
    }
    const down = state.offline || chat.refuses(req);
    if (down && req.url?.startsWith("/api/")) {
      res.writeHead(503).end();
      return;
    }
    if (state.oldWorker && req.url === "/worker.js") {
      res.writeHead(200, { "Content-Type": "application/javascript" })
        .end('self.oninstall = e => e.waitUntil(caches.open("slop-bot-static-old"));');
      return;
    }
    const upstream = forward(req);
    upstream.on("response", response => {
      state.answers.push(`${req.method} ${req.url} ${response.statusCode}`);
      if (chat.loses(req, response, res)) return;
      if (req.url?.endsWith("/FollowActivity")) streams.add(res);
      res.writeHead(response.statusCode!, response.headers);
      response.pipe(res);
      chat.watch(req, response, res);
      response.on("error", () => res.destroy());
    });
    upstream.on("error", () => res.destroy());
    res.on("close", () => { streams.delete(res); upstream.destroy(); });
    req.pipe(upstream);
  });
  tls.on("upgrade", (req, socket, head) => {
    if (!admitted(req)) {
      state.upgradesDenied++;
      socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
      return;
    }
    tunnel(forward(req), socket, head);
  });

  // Chromium's entire network is one CONNECT target. Even literal loopback
  // addresses go through this boundary, with no DNS or outbound dial.
  const network = createServer((_, res) => res.writeHead(403).end("network denied"));
  network.on("connect", (req, socket, head) => {
    const server = req.url === host + ":443" ? tls : req.url === new URL(voiceOrigin).host && state.voice ? voice : undefined;
    if (!state.admitted || !server) {
      socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
      return;
    }
    socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
    if (head.length) socket.unshift(head);
    server.emit("connection", socket);
  });
  network.listen(0, "127.0.0.1");
  await once(network, "listening");
  const address = network.address();
  assert.ok(address && typeof address === "object");
  return {
    state, chat, loseVoice,
    cookie: { name: "session", value: session, url: origin, secure: true, httpOnly: true },
    args: [
      "--proxy-server=http://127.0.0.1:" + address.port, "--proxy-bypass-list=" + ["<-loopback>", direct].filter(Boolean).join(";"),
      "--ignore-certificate-errors-spki-list=" + pin,
    ],
    disconnect() {
      assert.ok(streams.size);
      for (const stream of streams) stream.destroy();
    },
    close() { network.close(); tls.closeAllConnections(); voice.closeAllConnections(); },
  };
}
