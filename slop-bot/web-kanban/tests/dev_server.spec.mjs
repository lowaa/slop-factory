import { createServer as createHTTPServer, request } from "node:http";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { test, expect } from "playwright/test";
import { createServer } from "vite";
import { webConfig } from "../dev_server.mjs";

// A daemon that answers with what it was asked, behind a dev server with the
// page's own config.
async function serve(env, { login = "" } = {}) {
  const seen = [];
  const daemon = createHTTPServer((req, res) => {
    if (login && req.headers.authorization !== `Basic ${Buffer.from(login).toString("base64")}`) {
      res.writeHead(401, { "WWW-Authenticate": 'Basic realm="slop-bot", charset="UTF-8"' });
      res.end();
      return;
    }
    seen.push({ method: req.method, url: req.url, host: req.headers.host, origin: req.headers.origin });
    res.end("daemon");
  });
  daemon.listen(0, "127.0.0.1");
  await once(daemon, "listening");
  const target = `http://127.0.0.1:${daemon.address().port}`;
  const root = await mkdtemp(path.join(tmpdir(), "slop-web-"));
  await writeFile(path.join(root, "index.html"), "<title>page</title>");
  const config = webConfig(env, target);
  const vite = await createServer({
    ...config,
    configFile: false,
    root,
    logLevel: "silent",
    // Never on the network from a test; what it would listen on is checked
    // from the config.
    server: { ...config.server, host: "127.0.0.1", port: 0 },
  });
  await vite.listen();
  const { port } = vite.httpServer.address();
  return {
    target,
    seen,
    port,
    async ask(headers, { url = "/api/slopbot.v1.TicketService/ListTickets", method = "GET" } = {}) {
      const req = request({ host: "127.0.0.1", port, path: url, method, headers });
      req.end();
      const [res] = await once(req, "response");
      let body = "";
      for await (const chunk of res) body += chunk;
      return { status: res.statusCode, body, headers: res.headers };
    },
    async close() {
      await vite.close();
      daemon.closeAllConnections();
      daemon.close();
      await rm(root, { recursive: true, force: true });
    },
  };
}

const page = (host) => ({ host, origin: `http://${host}` });

test.describe("the dev server on this machine only", () => {
  let server;
  test.beforeEach(async () => {
    server = await serve({});
  });
  test.afterEach(() => server.close());

  test("listens on loopback, on its usual ports", () => {
    for (const env of [{}, { SLOP_WEB_NETWORK: "" }, { SLOP_WEB_NETWORK: "0" }, { SLOP_WEB_NETWORK: "off" }]) {
      const { server: dev, preview } = webConfig(env);
      expect([dev.host, dev.port, preview.host, preview.port]).toEqual(["127.0.0.1", 5173, "127.0.0.1", 4173]);
    }
  });

  test("forwards the page's own requests as the daemon's origin", async () => {
    for (const name of ["127.0.0.1", "localhost"]) {
      const res = await server.ask(page(`${name}:${server.port}`), { method: "POST" });
      expect(res.status).toBe(200);
    }
    await server.ask({ host: `localhost:${server.port}` }, { url: "/v1/attachments/a.png" });
    const host = new URL(server.target).host;
    expect(server.seen).toEqual([
      { method: "POST", url: "/api/slopbot.v1.TicketService/ListTickets", host, origin: server.target },
      { method: "POST", url: "/api/slopbot.v1.TicketService/ListTickets", host, origin: server.target },
      { method: "GET", url: "/v1/attachments/a.png", host, origin: undefined },
    ]);
  });

  test("refuses other sites, before the daemon hears of them", async () => {
    const own = `127.0.0.1:${server.port}`;
    for (const headers of [
      { host: own, origin: "https://evil.example" },
      { host: own, origin: "null" },
      // Another server on this machine is another site too.
      { host: own, origin: "http://127.0.0.1:1" },
      { host: own, "sec-fetch-site": "cross-site", "sec-fetch-mode": "no-cors" },
      { host: own, "sec-fetch-site": "same-site", "sec-fetch-mode": "cors" },
      { host: own, "sec-fetch-site": "cross-site", "sec-fetch-mode": "navigate", "sec-fetch-dest": "iframe" },
      // DNS rebinding: Host and Origin agree, on a name that isn't ours.
      page(`evil.example:${server.port}`),
      page(`192.168.1.20:${server.port}`),
      page(`mybox:${server.port}`),
    ]) {
      for (const method of ["GET", "POST", "OPTIONS"]) {
        const res = await server.ask(headers, { method });
        expect(res.status, JSON.stringify(headers)).toBe(403);
        expect(res.headers["access-control-allow-origin"]).toBeUndefined();
      }
    }
    expect(server.seen).toEqual([]);
  });

  test("says how to open it to the network", async () => {
    const res = await server.ask({ host: "192.168.1.20:5173" }, { url: "/" });
    expect(res.status).toBe(403);
    expect(res.body).toContain("SLOP_WEB_NETWORK=1");
  });

  test("lets a link from another site open the page", async () => {
    const res = await server.ask(
      { host: `localhost:${server.port}`, "sec-fetch-site": "cross-site", "sec-fetch-mode": "navigate", "sec-fetch-dest": "document", accept: "text/html" },
      { url: "/" },
    );
    expect(res.status).toBe(200);
    expect(res.body).toContain("<title>page</title>");
  });
});

test.describe("the dev server on the network", () => {
  let server;
  test.beforeEach(async () => {
    server = await serve({ SLOP_WEB_NETWORK: "box.example.net" });
  });
  test.afterEach(() => server.close());

  test("listens on every interface, on the same ports", () => {
    for (const value of ["1", "true", "box.example.net"]) {
      const { server: dev, preview } = webConfig({ SLOP_WEB_NETWORK: value });
      expect([dev.host, dev.port, preview.host, preview.port]).toEqual(["0.0.0.0", 5173, "0.0.0.0", 4173]);
    }
  });

  test("answers other devices by address, local name or a name it was given", async () => {
    for (const host of ["192.168.1.20", "[fd00::20]", "mybox", "MyBox.local", "mybox.lan", "box.example.net", "localhost"]) {
      const res = await server.ask(page(`${host}:5173`), { method: "POST" });
      expect(res.status, host).toBe(200);
    }
    // Behind a TLS proxy.
    const res = await server.ask({ host: "box.example.net", origin: "https://box.example.net" }, { method: "POST" });
    expect(res.status).toBe(200);
    expect(server.seen.map((r) => r.origin)).toEqual(Array(8).fill(server.target));
  });

  test("still refuses other sites", async () => {
    for (const headers of [
      { host: "192.168.1.20:5173", origin: "https://evil.example" },
      { host: "192.168.1.20:5173", origin: "http://192.168.1.21:5173" },
      { host: "192.168.1.20:5173", origin: "null" },
      page("evil.example:5173"),
      page("other.example.net:5173"),
      page("box.example.net.evil.example:5173"),
      { host: "evil.example/@mybox", origin: "http://mybox" },
    ]) {
      const res = await server.ask(headers, { method: "POST" });
      expect(res.status, JSON.stringify(headers)).toBe(403);
    }
    expect(server.seen).toEqual([]);
  });
});

// Unlike the daemon, this server gives the page itself to anyone, so it is a
// call that the browser is first asked for the login by.
for (const { password, status } of [{ password: "pw", status: 200 }, { password: "wrong", status: 401 }]) {
  test(`a daemon's login is the browser's to answer through the dev server: ${status}`, async ({ browser }) => {
    const server = await serve({}, { login: "any:pw" });
    const context = await browser.newContext({ httpCredentials: { username: "any", password } });
    try {
      const tab = await context.newPage();
      await tab.goto(`http://127.0.0.1:${server.port}/`);
      const got = await tab.evaluate(async () => (await fetch("/api/slopbot.v1.TicketService/ListTickets", { method: "POST" })).status);
      expect(got).toBe(status);
    } finally {
      await context.close();
      await server.close();
    }
  });
}
