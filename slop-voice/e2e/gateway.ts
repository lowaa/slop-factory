import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, randomUUID } from "node:crypto";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { type IncomingMessage, request } from "node:http";
import { createServer } from "node:https";
import { join } from "node:path";
import type { Duplex } from "node:stream";

export const host = "desk.example.test";

function certificate(home: string) {
  const keyFile = join(home, "key.pem");
  const cert = execFileSync("openssl", [
    "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
    "-days", "1", "-subj", "/CN=" + host, "-addext", "subjectAltName=DNS:" + host, "-keyout", keyFile,
  ], { stdio: ["ignore", "pipe", "ignore"] });
  const key = readFileSync(keyFile);
  const spki = createPublicKey(key).export({ type: "spki", format: "der" });
  return { key, cert, pin: createHash("sha256").update(spki).digest("base64") };
}

// Gateway is the HTTPS address in front of Slop Voice: it asks for a sign-in,
// and adds the secret that a browser can't.
export class Gateway {
  // Sent to Slop Voice in place of whatever the browser claims.
  secret = "";
  readonly pin: string;
  readonly #session = randomUUID();
  readonly #server;
  readonly #tunnels = new Set<[browser: Duplex, voice: Duplex]>();

  readonly #backend: () => string;

  constructor(home: string, backend: () => string) {
    this.#backend = backend;
    const { key, cert, pin } = certificate(home);
    this.pin = pin;
    this.#server = createServer({ key, cert }, (req, res) => {
      if (!this.#admits(req)) {
        res.writeHead(403).end("sign in first");
        return;
      }
      const upstream = this.#forward(req);
      upstream.on("response", answer => {
        res.writeHead(answer.statusCode!, answer.headers);
        answer.pipe(res);
      });
      upstream.on("error", () => res.writeHead(502).end());
      req.pipe(upstream);
    });
    this.#server.on("upgrade", (req, socket, head) => this.#upgrade(req, socket, head));
  }

  async listen() {
    this.#server.listen(0, "127.0.0.1");
    await once(this.#server, "listening");
    const address = this.#server.address();
    assert.ok(address && typeof address === "object");
    return address.port;
  }

  get cookie() {
    return { name: "session", value: this.#session, domain: host, path: "/", secure: true, httpOnly: true };
  }

  // Cuts every stream, as a phone leaving the network does.
  cut() {
    for (const [browser] of this.#tunnels) browser.destroy();
  }

  // Lets nothing more through, while every connection stays open.
  stall() {
    for (const [browser, voice] of this.#tunnels) {
      browser.unpipe(voice);
      voice.unpipe(browser);
    }
  }

  close() {
    this.cut();
    this.#server.close();
    this.#server.closeAllConnections();
  }

  #admits(req: IncomingMessage) {
    return req.headers.cookie === "session=" + this.#session;
  }

  #forward(req: IncomingMessage) {
    const { cookie: _, ...headers } = req.headers;
    delete headers["x-slop-voice-secret"];
    if (this.secret) headers["x-slop-voice-secret"] = this.secret;
    return request(this.#backend(), { method: req.method, path: req.url, headers });
  }

  #upgrade(req: IncomingMessage, browser: Duplex, head: Buffer) {
    browser.on("error", () => browser.destroy());
    if (!this.#admits(req)) {
      browser.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
      return;
    }
    const upstream = this.#forward(req);
    upstream.on("error", () => browser.destroy());
    upstream.on("response", answer => {
      answer.resume();
      browser.end(`HTTP/1.1 ${answer.statusCode} Refused\r\nConnection: close\r\n\r\n`);
    });
    upstream.on("upgrade", (answer, voice: Duplex, rest) => {
      const pair: [Duplex, Duplex] = [browser, voice];
      this.#tunnels.add(pair);
      voice.on("error", () => voice.destroy());
      voice.on("close", () => browser.destroy());
      browser.on("close", () => {
        this.#tunnels.delete(pair);
        voice.destroy();
      });
      const headers = Object.entries(answer.headers).map(([name, value]) => `${name}: ${[value].flat().join(", ")}\r\n`).join("");
      browser.write(`HTTP/1.1 101 Switching Protocols\r\n${headers}\r\n`);
      if (rest.length) browser.write(rest);
      if (head.length) voice.write(head);
      voice.pipe(browser).pipe(voice);
    });
    upstream.end();
  }
}
