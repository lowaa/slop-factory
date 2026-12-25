import { execFileSync } from "node:child_process";
import { createHash, createPublicKey } from "node:crypto";
import { readFileSync } from "node:fs";
import type { ClientRequest } from "node:http";
import { join } from "node:path";
import type { Duplex } from "node:stream";

export const host = "desk.example.test";

// certificate makes one for host. Chromium takes it when it is told the pin,
// with --ignore-certificate-errors-spki-list.
export function certificate(home: string) {
  const keyFile = join(home, "key.pem");
  const cert = execFileSync("openssl", [
    "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
    "-days", "1", "-subj", "/CN=" + host, "-addext", "subjectAltName=DNS:" + host, "-keyout", keyFile,
  ], { stdio: ["ignore", "pipe", "ignore"] });
  const key = readFileSync(keyFile);
  const spki = createPublicKey(key).export({ type: "spki", format: "der" });
  return { key, cert, pin: createHash("sha256").update(spki).digest("base64") };
}

// Tunnels are the upgraded connections that a gateway passes on.
export class Tunnels {
  // Each browser's connection, and the server's once it has upgraded.
  readonly #open = new Map<Duplex, Duplex | undefined>();

  // Sends upstream, the browser's request for an upgrade, and joins the two
  // connections if the server agrees.
  join(upstream: ClientRequest, browser: Duplex, head: Buffer) {
    this.#open.set(browser, undefined);
    browser.on("error", () => browser.destroy());
    browser.on("close", () => {
      this.#open.delete(browser);
      upstream.destroy();
    });
    upstream.on("error", () => browser.destroy());
    upstream.on("response", answer => {
      answer.resume();
      browser.end(`HTTP/1.1 ${answer.statusCode} Refused\r\nConnection: close\r\n\r\n`);
    });
    upstream.on("upgrade", (answer, server: Duplex, rest) => {
      this.#open.set(browser, server);
      server.on("error", () => server.destroy());
      server.on("close", () => browser.destroy());
      browser.on("close", () => server.destroy());
      const headers = Object.entries(answer.headers).map(([name, value]) => `${name}: ${[value].flat().join(", ")}\r\n`).join("");
      browser.write(`HTTP/1.1 101 Switching Protocols\r\n${headers}\r\n`);
      if (rest.length) browser.write(rest);
      if (head.length) server.write(head);
      server.pipe(browser).pipe(server);
    });
    upstream.end();
  }

  // Cuts every connection with no goodbye, as a phone leaving the network does.
  cut() {
    for (const browser of this.#open.keys()) browser.destroy();
  }

  // Lets nothing more through, while every connection stays open.
  stall() {
    for (const [browser, server] of this.#open) {
      if (!server) continue;
      browser.unpipe(server);
      server.unpipe(browser);
    }
  }
}
