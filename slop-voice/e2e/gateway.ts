import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { type IncomingMessage, request } from "node:http";
import { createServer } from "node:https";
import type { Duplex } from "node:stream";
import { certificate, host, Tunnels } from "@slop-factory/voice/e2e_gateway";

// Gateway is the HTTPS address in front of Slop Voice: it asks for a sign-in,
// and adds the secret that a browser can't.
export class Gateway {
  // Sent to Slop Voice in place of whatever the browser claims.
  secret = "";
  readonly pin: string;
  readonly #session = randomUUID();
  readonly #server;
  readonly #tunnels = new Tunnels();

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
    this.#tunnels.cut();
  }

  // Lets nothing more through, while every connection stays open.
  stall() {
    this.#tunnels.stall();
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
    if (!this.#admits(req)) {
      browser.on("error", () => browser.destroy());
      browser.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
      return;
    }
    this.#tunnels.join(this.#forward(req), browser, head);
  }
}
